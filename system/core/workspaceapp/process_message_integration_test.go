//go:build integration

package workspaceapp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/internal/integrationtest"
)

// このファイルのテストは、チャットの発言を本番と同じ入口（ProcessMessage）から流し、外から見える結果
// （返信、モデレーターへの記録、ブロック、Firestore の内容）だけを確かめる。
// 内部の関数やモックの呼び出し順には触れないため、コマンド層や Repository を分割しても変更は要らない。

type chatUser struct {
	id, name            string
	isModerator, member bool
	pastSec             int // enterTargets より前の累計作業時間
}

var (
	chatModerator = chatUser{id: "UCsyntheticChatModerator1", name: "司会", isModerator: true, pastSec: 7200}
	chatViewer    = chatUser{id: "UCsyntheticChatViewer0001", name: "花"}
	chatGeneral   = chatUser{id: "UCsyntheticChatGeneral001", name: "一般席の人", pastSec: 3600}
	chatMember    = chatUser{id: "UCsyntheticChatMember0001", name: "メンバー席の人", member: true, pastSec: 1800}
)

// failingChatBot は、投稿とブロックを記録する。banErr を設定するとブロックが失敗する。
type failingChatBot struct {
	recordingLiveChatBot
	banErr error
	banned []string
	// postErr を設定すると、投稿が失敗する。
	postErr error
}

func (b *failingChatBot) PostMessage(ctx context.Context, message string) error {
	if b.postErr != nil {
		return b.postErr
	}
	return b.recordingLiveChatBot.PostMessage(ctx, message)
}

func (b *failingChatBot) BanUser(_ context.Context, userID string) error {
	b.banned = append(b.banned, userID)
	return b.banErr
}

// failingLogBot は、モデレーターへの記録を残す。err を設定すると送信が失敗する。
type failingLogBot struct {
	recordingAlertBot
	err error
}

func (b *failingLogBot) SendMessage(ctx context.Context, message string) error {
	if b.err != nil {
		return b.err
	}
	return b.recordingAlertBot.SendMessage(ctx, message)
}

type chatRoom struct {
	t    *testing.T
	repo *hookedRepository
	app  *WorkspaceApp
	chat *failingChatBot
	logs *failingLogBot
	now  time.Time
	// ngWords は、say で送る発言を確認する NG ワード。
	ngWords NGWordConfig
}

func newChatRoom(t *testing.T) *chatRoom {
	t.Helper()
	integrationtest.ResetFirestore(t)
	require.NoError(t, i18n.LoadLocaleFolderFS())
	constants := raceConstants
	constants.MinWorkTimeMin, constants.MinBreakDurationMin, constants.MinBreakIntervalMin = 5, 5, 10
	constants.RecentThresholdMin = 150
	now := time.Date(2025, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	r := &chatRoom{
		t:    t,
		repo: &hookedRepository{FirestoreControllerImplements: integrationtest.NewFirestoreController(t)},
		chat: &failingChatBot{},
		logs: &failingLogBot{},
		now:  now,
	}
	_, err := r.repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(context.Background(), constants)
	require.NoError(t, err)
	r.app = newRaceApp(r.repo, constants, func() time.Time { return r.now }).WorkspaceApp
	r.app.LiveChatBot, r.app.logModeratorsBot = r.chat, r.logs
	return r
}

// say は user の発言を1件処理し、その発言への返信を返す。
func (r *chatRoom) say(user chatUser, message string) ([]string, error) {
	before := len(r.chat.Messages())
	ctx := WithSourceLiveChatID(context.Background(), firstChatLiveChatID)
	err := r.app.ProcessMessage(ctx, r.ngWords, message, user.id, user.name, "https://example.com/"+user.id, user.isModerator, false, user.member)
	return r.chat.Messages()[before:], err
}

func (r *chatRoom) mustSay(user chatUser, message string) string {
	r.t.Helper()
	replies, err := r.say(user, message)
	require.NoError(r.t, err)
	require.Len(r.t, replies, 1, "返信は1回だけ")
	return replies[0]
}

// seatOf は、席の内容のうち配信画面と退室時刻に表れるものを1行で表す。
func (r *chatRoom) seatOf(user chatUser) string {
	r.t.Helper()
	seats := seatsOfUser(r.t, r.repo.FirestoreControllerImplements, user.id)
	if len(seats) == 0 {
		return ""
	}
	require.Len(r.t, seats, 1)
	s := seats[0]
	assert.Equal(r.t, user.name, s.UserDisplayName)
	assert.Equal(r.t, "https://example.com/"+user.id, s.UserProfileImageURL)
	return fmt.Sprintf("%d番 %s「%s」%s 入室%s 退室%s 状態%s-%s", s.SeatID, s.State, s.WorkName, s.MenuCode,
		hhmm(s.EnteredAt), hhmm(s.Until), hhmm(s.CurrentStateStartedAt), hhmm(s.CurrentStateUntil))
}

func hhmm(at time.Time) string {
	if at.IsZero() {
		return "なし"
	}
	return at.In(timeutil.JapanLocation()).Format("15:04")
}

func readAll[T any](r *chatRoom, collection, orderBy string) []T {
	r.t.Helper()
	docs, err := r.repo.FirestoreClient().Collection(collection).OrderBy(orderBy, firestore.Asc).Documents(context.Background()).GetAll()
	require.NoError(r.t, err)
	rows := make([]T, len(docs))
	for i, doc := range docs {
		require.NoError(r.t, doc.DataTo(&rows[i]))
	}
	return rows
}

// snapshot は、コマンドが変更しうる全コレクションの内容を返す。
// 着席制限のリストは判定結果のキャッシュで、トランザクションの成否によらず残す仕様のため含めない。
func (r *chatRoom) snapshot() map[string]map[string]any {
	r.t.Helper()
	contents := map[string]map[string]any{}
	for _, collection := range []string{
		repository.CONFIG, repository.SEATS, repository.MemberSeats, repository.USERS,
		repository.UserActivities, repository.WorkSegments, repository.OrderHistory,
	} {
		docs, err := r.repo.FirestoreClient().Collection(collection).Documents(context.Background()).GetAll()
		require.NoError(r.t, err)
		for _, doc := range docs {
			contents[collection+"/"+doc.Ref.ID] = doc.Data()
		}
	}
	return contents
}

func (r *chatRoom) user(user chatUser) repository.UserDoc {
	r.t.Helper()
	doc, err := r.repo.ReadUser(context.Background(), nil, user.id)
	require.NoError(r.t, err)
	return doc
}

// historyOf は、user の作業区間・入退室と休憩・注文の記録を、それぞれ古い順に返す。
func (r *chatRoom) historyOf(user chatUser) (segments, activities, orders []string) {
	r.t.Helper()
	for _, s := range readAll[repository.WorkSegmentDoc](r, repository.WorkSegments, "started-at") {
		if s.UserID == user.id {
			segments = append(segments, fmt.Sprintf("%d番 %s「%s」%s-%s %d秒", s.SeatID, s.SegmentType, s.WorkName, hhmm(s.StartedAt), hhmm(s.EndedAt), s.DurationSec))
		}
	}
	for _, a := range readAll[repository.UserActivityDoc](r, repository.UserActivities, repository.TakenAtDocProperty) {
		if a.UserID == user.id {
			activities = append(activities, fmt.Sprintf("%d番 %s %s", a.SeatID, a.ActivityType, hhmm(a.TakenAt)))
		}
	}
	for _, o := range readAll[repository.OrderHistoryDoc](r, repository.OrderHistory, repository.OrderedAtDocProperty) {
		if o.UserID == user.id {
			orders = append(orders, fmt.Sprintf("%d番 %s %s", o.SeatID, o.MenuCode, hhmm(o.OrderedAt)))
		}
	}
	return segments, activities, orders
}

// savedOf は、user について保存されている席・記録・利用者の情報をまとめて返す。
func (r *chatRoom) savedOf(user chatUser) string {
	r.t.Helper()
	segments, activities, orders := r.historyOf(user)
	slices.Sort(activities) // 席移動の退室と入室は同じ時刻で、読み出す順が決まらない
	doc := r.user(user)
	seat := r.seatOf(user)
	for _, s := range seatsOfUser(r.t, r.repo.FirestoreControllerImplements, user.id) {
		// ランク機能は終了したため、席の rank と rank-visible は固定値しか書かない。
		assert.Equal(r.t, 1, s.Appearance.Rank)
		assert.False(r.t, s.Appearance.RankVisible)
	}
	parts := []string{seat, strings.Join(segments, "、"), strings.Join(activities, "、"), strings.Join(orders, "、")}
	for i := range parts {
		parts[i] = cmp.Or(parts[i], "なし")
	}
	// ランクポイントとランク表示は廃止したため、どのコマンドも書き換えない（新規の利用者のまま 0 / false）。
	assert.Equal(r.t, 0, doc.RankPoint)
	assert.False(r.t, doc.RankVisible)
	parts = append(parts, fmt.Sprintf("累計%d秒 本日%d秒 既定%d分 色%s 入室%s 退室%s", doc.TotalStudySec, doc.DailyTotalStudySec,
		doc.DefaultStudyMin, cmp.Or(doc.FavoriteColor, "なし"), hhmm(doc.LastEntered), hhmm(doc.LastExited)))
	return strings.Join(parts, " | ")
}

// 1人の利用者が入室から退室までに使うコマンドの、返信・席の内容・残る記録を、発言の文字列から通して固定する。
func TestProcessMessageSessionFromEnterToExit(t *testing.T) {
	r := newChatRoom(t)
	start := r.now
	for _, step := range []struct {
		atMin                int
		message, reply, seat string
	}{
		{0, "!2 work 数学 min 60 order 1", "@花 さんが作業を始めました🔥（作業内容：\"数学\"、最大60分、2番席）紅茶の注文を受け付けました🍽（本日1回目）終わるときは「!out」で退室できます🚪", "2番 work「数学」black-tea 入室12:00 退室13:00 状態12:00-13:00"},
		{20, "!change w 英語 m 90", "@花 さん、作業内容を\"英語\"に更新しました✍️（2番席）入室時間を90分に変更しました。現在20分入室中、自動退室まで残り70分です⏱️", "2番 work「英語」black-tea 入室12:00 退室13:30 状態12:00-13:30"},
		{30, "!break 15", "@花 さんが休憩します☕（最大15分、2番席）", "2番 break「英語」black-tea 入室12:00 退室13:30 状態12:30-12:45"},
		{35, "!more 5", "@花 さん、休憩時間を5分延長しました。作業再開まで残り15分です☕現在35分入室中、自動退室まで残り55分です⏳", "2番 break「英語」black-tea 入室12:00 退室13:30 状態12:30-12:50"},
		{40, "!resume 国語", "@花 さんが作業を再開します🔥（2番席、自動退室まで50分）", "2番 work「国語」black-tea 入室12:00 退室13:30 状態12:40-13:30"},
		{45, "!okawari 30", "@花 さん、自動退室までの時間を30分延長しました⏱️現在45分入室中、自動退室まで残り75分です⏳", "2番 work「国語」black-tea 入室12:00 退室14:00 状態12:40-14:00"},
		{45, "!order -", "@花 さん、食器を下げました🍽️", "2番 work「国語」 入室12:00 退室14:00 状態12:40-14:00"},
		{46, "!order 1", "@花 さん、紅茶の注文を受け付けました🍽（本日2回目）", "2番 work「国語」black-tea 入室12:00 退室14:00 状態12:40-14:00"},
		{46, "!my rank on min 40", "@花 さん、ランク機能は終了しました。席の色は累計作業時間で変わり、1000時間ごとに★が増えます⭐デフォルト作業時間を40分に設定しました⏱️", "2番 work「国語」black-tea 入室12:00 退室14:00 状態12:40-14:00"},
		{50, "!seat", "@花 さんは2番席で作業中です💪現在50分入室中、作業時間は40分、自動退室まで残り70分です📊", "2番 work「国語」black-tea 入室12:00 退室14:00 状態12:40-14:00"},
		{50, "!3", "@花 さんが席を移動しました🚶 2→3番席「国語」+40分（あと70分で自動退室）", "3番 work「国語」black-tea 入室12:50 退室14:00 状態12:50-14:00"},
		{60, "!clear", "@花 さん、作業内容をリセットしました🧹（3番席）", "3番 work「」black-tea 入室12:50 退室14:00 状態12:50-14:00"},
		{70, "!info", "@花 さん ［⏱️本日の作業時間：1時間0分］ ［📊累計作業時間：1時間0分］［🏃連続1日目］", "3番 work「」black-tea 入室12:50 退室14:00 状態12:50-14:00"},
		{70, "!out", "@花 さんが退室しました🚪（+ 20分、3番席）今日の合計 1時間・累計 1時間", ""},
		{75, "!out", "@花 さん、すでに退室しています（前回の退室時刻：13時10分）⏰", ""},
		{80, "!more", "@花 さん、入室中のみ使えるコマンドです🚪", ""},
	} {
		r.now = start.Add(time.Duration(step.atMin) * time.Minute)
		assert.Equal(t, step.reply, r.mustSay(chatViewer, step.message), step.message)
		assert.Equal(t, step.seat, r.seatOf(chatViewer), step.message)
	}

	segments, activities, orders := r.historyOf(chatViewer)
	assert.Equal(t, []string{
		"2番 work「数学」12:00-12:20 1200秒",
		"2番 work「英語」12:20-12:30 600秒",
		"2番 break「英語」12:30-12:40 600秒",
		"2番 work「国語」12:40-12:50 600秒",
		"3番 work「国語」12:50-13:00 600秒",
		"3番 work「」13:00-13:10 600秒",
	}, segments)
	// 席移動の退室と入室は同じ時刻なので、並び順は問わない。
	assert.ElementsMatch(t, []string{
		"2番 enter-room 12:00", "2番 start-break 12:30", "2番 end-break 12:40", "2番 exit-room 12:50",
		"3番 enter-room 12:50", "3番 exit-room 13:10",
	}, activities)
	assert.Equal(t, []string{"2番 black-tea 12:00", "2番 black-tea 12:46"}, orders)

	user := r.user(chatViewer)
	assert.Equal(t, 60*60, user.TotalStudySec)
	assert.Equal(t, 60*60, user.DailyTotalStudySec)
	assert.Equal(t, 40, user.DefaultStudyMin)
	assert.True(t, user.RegistrationDate.Equal(start))
	assert.True(t, user.LastEntered.Equal(start.Add(50*time.Minute)))
	assert.True(t, user.LastExited.Equal(start.Add(70*time.Minute)))
}

// 初めての通常発言で利用者を登録して歓迎し、2回目以降の発言では登録日を変えない。
func TestProcessMessageWelcomesOnlyFirstOrdinaryMessage(t *testing.T) {
	r := newChatRoom(t)
	viewer := chatUser{id: firstChatTargetUserA, name: "テストユーザー"}
	registeredAt := r.now

	assert.Equal(t, firstChatWelcomeReply, r.mustSay(viewer, "こんにちは"))
	assert.Empty(t, r.seatOf(viewer))
	assert.True(t, r.user(viewer).RegistrationDate.Equal(registeredAt))
	assert.True(t, r.user(viewer).LastEntered.IsZero())

	r.now = r.now.Add(24 * time.Hour)
	replies, err := r.say(viewer, "こんにちは")
	require.NoError(t, err)
	assert.Empty(t, replies)
	assert.True(t, r.user(viewer).RegistrationDate.Equal(registeredAt))
	assert.Len(t, readAll[repository.UserDoc](r, repository.USERS, firestore.DocumentID), 1)
}

func TestProcessMessageFirstInRepliesOnlyWithEntryAndOutHint(t *testing.T) {
	r := newChatRoom(t)
	viewer := chatUser{id: firstChatTargetUserA, name: "テストユーザー"}

	reply := r.mustSay(viewer, "!in")
	assert.True(t, strings.HasPrefix(reply, "@テストユーザー さんが作業を始めました"), "%q", reply)
	assert.True(t, strings.HasSuffix(reply, "終わるときは「!out」で退室できます🚪"), "%q", reply)
	assert.NotContains(t, reply, "ようこそ")
	assert.NotEmpty(t, r.seatOf(viewer))
	assert.True(t, r.user(viewer).LastEntered.Equal(r.now))

	replies, err := r.say(viewer, "こんにちは")
	require.NoError(t, err)
	assert.Empty(t, replies)
}

// 退室の方法の一言は、初めて入室したときの返信にだけ足し、退室した後の入室には足さない。一般席とメンバー席で同じ扱いにする。
// 発言だけで利用者として登録済みでも、入室したことがなければ初めての入室とする。
func TestProcessMessageSuggestsOutOnlyOnFirstEntry(t *testing.T) {
	r := newChatRoom(t)
	const hint = "終わるときは「!out」で退室できます🚪"
	for _, tc := range []struct {
		user    chatUser
		command string
	}{
		{chatViewer, "!1"},
		{chatMember, "/1"},
	} {
		replies, err := r.say(tc.user, "こんにちは") // 歓迎を出さない組の利用者も登録する。
		require.NoError(t, err)
		assert.Empty(t, replies)
		first := r.mustSay(tc.user, tc.command)
		assert.True(t, strings.HasSuffix(first, hint), "初めての入室: %s", first)
		r.now = r.now.Add(10 * time.Minute)
		r.mustSay(tc.user, "!out")
		r.now = r.now.Add(10 * time.Minute)
		again := r.mustSay(tc.user, tc.command)
		assert.Contains(t, again, "作業を始めました")
		assert.NotContains(t, again, hint, "2回目の入室")
	}
}

// 登録から24時間以内の初めての入室は、保存された登録の時刻から判定し、日ごとの合計だけを残す。利用者の文書の項目は増やさない。
func TestProcessMessageRecordsFirstChatWelcomeCounts(t *testing.T) {
	r := newChatRoom(t)
	written := make(chan error, 1)
	r.app.addFirstChatWelcomeCounts = func(ctx context.Context, itemsByDay map[string][]string) error {
		err := r.repo.AddFirstChatWelcomeCounts(ctx, itemsByDay)
		written <- err
		return err //nolint:wrapcheck // 結果をそのまま返す。
	}
	recorded := func(user chatUser, message string) {
		t.Helper()
		_, err := r.say(user, message)
		require.NoError(t, err)
		require.NoError(t, <-written)
	}
	target := chatUser{id: firstChatTargetUserA, name: "出す組の人"}
	holdout := chatUser{id: firstChatHoldoutUser, name: "出さない組の人"}
	ref := r.repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.FirstChatWelcomeCountsDocName)

	r.now = time.Date(2025, 10, 24, 23, 0, 0, 123456789, timeutil.JapanLocation())
	recorded(target, "こんにちは")
	r.now = r.now.Add(time.Minute)
	recorded(holdout, "こんにちは")
	r.now = r.now.Add(2 * time.Hour)
	recorded(target, "!1")
	r.now = r.now.Add(24 * time.Hour)
	recorded(holdout, "!2")

	doc, err := ref.Get(context.Background())
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"days": map[string]any{
		"2025-10-24": map[string]any{"welcome-target": int64(1), "welcome-posted": int64(1), "welcome-holdout": int64(1), "welcome-target-entered": int64(1)},
		"2025-10-25": map[string]any{"first-entries": int64(1)},
		"2025-10-26": map[string]any{"first-entries": int64(1)},
	}}, doc.Data())
}

// メンバー限定ルームの案内は、メンバーが一般席へ新しく入室したときだけ、30日に1回まで足す。
// 初めての入室では退室の方法を優先し、席の移動とメンバー席への入室では出さない。
func TestProcessMessageSuggestsMemberRoomToMemberInGeneralSeat(t *testing.T) {
	r := newChatRoom(t)
	moderator := chatModerator
	moderator.member = true
	leave := func(user chatUser) {
		r.now = r.now.Add(10 * time.Minute)
		r.mustSay(user, "!out")
		r.now = r.now.Add(10 * time.Minute)
	}

	for _, user := range []chatUser{chatMember, chatViewer, moderator} {
		first := r.mustSay(user, "!in")
		assert.Contains(t, first, "作業を始めました")
		assert.NotContains(t, first, memberRoomHintJA, "初めての入室")
		leave(user)
	}
	for _, user := range []chatUser{chatViewer, moderator} {
		reply := r.mustSay(user, "!in")
		assert.Contains(t, reply, "作業を始めました")
		assert.NotContains(t, reply, memberRoomHintJA, "メンバーでない人とモデレーター")
		leave(user) // おまかせの席が、この後で番号を指定する席をふさがないようにする。
	}

	reply := r.mustSay(chatMember, "/1")
	assert.Contains(t, reply, "作業を始めました")
	assert.NotContains(t, reply, memberRoomHintJA, "メンバー席への入室")
	r.now = r.now.Add(10 * time.Minute)
	reply = r.mustSay(chatMember, "!3")
	assert.Contains(t, reply, "席を移動しました")
	assert.NotContains(t, reply, memberRoomHintJA, "メンバー席から一般席への移動")
	leave(chatMember)

	const entered = "@メンバー席の人 さんが作業を始めました🔥（最大120分、3番席）"
	assert.Equal(t, entered+memberRoomHintJA, r.mustSay(chatMember, "!3"), "一般席への新しい入室")
	leave(chatMember)
	assert.Equal(t, entered, r.mustSay(chatMember, "!3"), "30日以内の2回目")
}

// 投稿に失敗した回も30日の枠を使い、すぐ後の入室では出さない。入室は成功したままにする。
func TestProcessMessageMemberRoomHintIsNotRetriedAfterPostFailure(t *testing.T) {
	r := newChatRoom(t)
	r.enterAndLeave(chatMember, "!1")

	r.chat.postErr = errors.New("synthetic post failure")
	replies, err := r.say(chatMember, "!1")
	require.NoError(t, err)
	assert.Empty(t, replies)
	assert.NotEmpty(t, r.seatOf(chatMember), "投稿に失敗しても入室している")

	r.chat.postErr = nil
	r.now = r.now.Add(10 * time.Minute)
	r.mustSay(chatMember, "!out")
	r.now = r.now.Add(10 * time.Minute)
	assert.Equal(t, "@メンバー席の人 さんが作業を始めました🔥（最大120分、1番席）", r.mustSay(chatMember, "!1"))
}

// 席番号の案内が出た入室では譲り、その後の別の入室でメンバー限定ルームの案内を出す。
func TestProcessMessageMemberRoomHintFollowsSeatNumberHintOnLaterEntry(t *testing.T) {
	r := newChatRoom(t)
	r.mustSay(chatGeneral, "!4") // おまかせの席が4番になると席番号の案内が出ないため、ほかの人で埋める。
	r.enterAndLeave(chatMember, "!1")

	replies, err := r.say(chatMember, "!in 4")
	require.NoError(t, err)
	require.Len(t, replies, 2)
	assert.Contains(t, replies[0], "作業を始めました")
	assert.NotContains(t, replies[0], memberRoomHintJA)
	assert.Contains(t, replies[1], "「!4」", "席番号の案内")

	r.now = r.now.Add(10 * time.Minute)
	r.mustSay(chatMember, "!out")
	r.now = r.now.Add(10 * time.Minute)
	assert.Equal(t, "@メンバー席の人 さんが作業を始めました🔥（最大120分、1番席）"+memberRoomHintJA, r.mustSay(chatMember, "!1"))
}

// enterAndLeave は user を入室させ、10分後に退室させて、さらに10分進める。
func (r *chatRoom) enterAndLeave(user chatUser, command string) {
	r.t.Helper()
	require.Contains(r.t, r.mustSay(user, command), "作業を始めました")
	r.now = r.now.Add(10 * time.Minute)
	r.mustSay(user, "!out")
	r.now = r.now.Add(10 * time.Minute)
}

// enterTargets は、発言者とは別の2人を、一般席1番とメンバー席1番に座らせ、10分進める。
// 操作する司会も一般席3番で作業中にし、累計も人ごとに変えて、対象と発言者の取り違えが席と記録に表れるようにする。
func (r *chatRoom) enterTargets() {
	r.t.Helper()
	for _, user := range []chatUser{chatGeneral, chatMember, chatModerator} {
		require.NoError(r.t, r.repo.CreateUser(context.Background(), nil, user.id, repository.UserDoc{TotalStudySec: user.pastSec, RegistrationDate: r.now}))
	}
	r.mustSay(chatGeneral, "!1 一般の作業")
	r.mustSay(chatMember, "/1 メンバーの作業")
	r.mustSay(chatModerator, "!3 司会の作業")
	r.now = r.now.Add(10 * time.Minute)
}

// 直前に処理した人のモデレーター権限やメンバー資格は、次の人の発言へ持ち越さない。
func TestProcessMessageDoesNotCarryPrivilegesToNextUser(t *testing.T) {
	r := newChatRoom(t)
	r.enterTargets()
	r.mustSay(chatViewer, "!info") // 利用者の登録を先に済ませる
	before := r.snapshot()

	for _, command := range []string{"!kick", "/kick", "!check", "/check", "!block", "/block"} {
		require.Equal(t, "@司会 さん、情報を送信しました📨", r.mustSay(chatModerator, "!check 1"))
		logs := len(r.logs.Alerts())
		want := fmt.Sprintf("@花 さんは「!%s」コマンドを使用できません🔒", command[1:])
		assert.Equal(t, want, r.mustSay(chatViewer, command+" 1"))
		assert.Len(t, r.logs.Alerts(), logs, "席の情報をモデレーターへ送らない")
	}
	r.mustSay(chatMember, "!info")
	assert.Equal(t, "@花 さん、メンバー限定席に座るには、メンバー登録が必要です🍀", r.mustSay(chatViewer, "/2"))

	r.app.Configs.Constants.YoutubeMembershipEnabled = false
	assert.Equal(t, "@メンバー席の人 さん、現在メンバーシップ機能は利用できません", r.mustSay(chatMember, "/2"))

	assert.Empty(t, r.chat.banned)
	assert.Equal(t, before, r.snapshot())
}

// !kick と !block は、指定した席の人だけを退室させ、その人の作業時間として記録する。
// 操作した司会と、もう一方のルームの同じ番号の席は変わらない。
func TestProcessMessageModeratorCommandsAffectOnlyTarget(t *testing.T) {
	for _, command := range []struct {
		message, action string
		target, other   chatUser
		isMemberSeat    bool
	}{
		{"!kick 1", "1番席の一般席の人さんを退室させます。", chatGeneral, chatMember, false},
		{"/kick 1", "VIP1番席のメンバー席の人さんを退室させます。", chatMember, chatGeneral, true},
		{"!block 1", "1番席の一般席の人さんをブロックします。", chatGeneral, chatMember, false},
		{"/block 1", "VIP1番席のメンバー席の人さんをブロックします。", chatMember, chatGeneral, true},
	} {
		t.Run(command.message, func(t *testing.T) {
			r := newChatRoom(t)
			r.enterTargets()
			moderatorSeat, otherSeat := r.seatOf(chatModerator), r.seatOf(command.other)
			moderatorDoc, otherDoc := r.user(chatModerator), r.user(command.other)
			workName, seatName := "一般の作業", "1"
			if command.isMemberSeat {
				workName, seatName = "メンバーの作業", "VIP1"
			}

			reply := r.mustSay(chatModerator, command.message)

			assert.Equal(t, fmt.Sprintf("@司会 さん、%s@%s さんが退室しました🚪 （+ 10分、%s番席）", command.action, command.target.name, seatName), reply)
			assert.Empty(t, r.seatOf(command.target))
			assert.Equal(t, command.target.pastSec+10*60, r.user(command.target).TotalStudySec)
			assert.True(t, r.user(command.target).LastExited.Equal(r.now))
			segments := readAll[repository.WorkSegmentDoc](r, repository.WorkSegments, "started-at")
			require.Len(t, segments, 1)
			assert.Equal(t, command.target.id, segments[0].UserID)
			assert.Equal(t, command.isMemberSeat, segments[0].IsMemberSeat)

			assert.Equal(t, moderatorSeat, r.seatOf(chatModerator))
			assert.Equal(t, otherSeat, r.seatOf(command.other))
			assert.Equal(t, moderatorDoc, r.user(chatModerator))
			assert.Equal(t, otherDoc, r.user(command.other))

			logs := r.logs.Alerts()
			require.Len(t, logs, 1)
			operator, details, _ := strings.Cut(logs[0], "\n")
			assert.True(t, strings.HasPrefix(operator, "司会さん、"), operator)
			assert.Equal(t, fmt.Sprintf("チャンネル名: %s\n作業名: %s\n入室時間: 10分\nチャンネルURL: https://youtube.com/channel/%s",
				command.target.name, workName, command.target.id), details)
			if strings.HasSuffix(command.message, "block 1") {
				assert.Equal(t, []string{command.target.id}, r.chat.banned)
			} else {
				assert.Empty(t, r.chat.banned)
			}
		})
	}
}

// !check は、席の情報をモデレーターにだけ送り、何も変更しない。
func TestProcessMessageCheckSendsSeatInfoToModeratorsOnly(t *testing.T) {
	r := newChatRoom(t)
	r.enterTargets()
	before := r.snapshot()

	assert.Equal(t, "@司会 さん、情報を送信しました📨", r.mustSay(chatModerator, "/check 1"))
	assert.Equal(t, "@司会 さん、その番号の席は誰も使用していません🪑", r.mustSay(chatModerator, "!check 2"))

	assert.Equal(t, []string{"司会さん、VIP1番席のユーザー情報です。\nチャンネル名: メンバー席の人\n入室時間: 10分\n作業名: メンバーの作業\n" +
		"自動退室まで110分\nチャンネルURL: https://youtube.com/channel/" + chatMember.id}, r.logs.Alerts())
	assert.Equal(t, before, r.snapshot())
}

// 退室が確定した後の外部への送信に失敗しても、退室は取り消さない。
// 席はもう空いていて同じコマンドはやり直せないため、失敗は呼び出し元へ返してオーナーに知らせる。
func TestProcessMessageKeepsExitWhenDeliveryFailsAfterCommit(t *testing.T) {
	errDelivery := errors.New("synthetic delivery failure")
	const exited = "@一般席の人 さんが退室しました🚪 （+ 10分、1番席）"
	for _, tc := range []struct {
		name, message, reply string
		banErr, logErr       error
		wantInError          string
	}{
		{name: "kick の記録", message: "!kick 1", logErr: errDelivery, reply: "@司会 さん、1番席の一般席の人さんを退室させます。" + exited},
		{name: "block の記録", message: "!block 1", logErr: errDelivery, reply: "@司会 さん、1番席の一般席の人さんをブロックします。" + exited},
		{name: "block のブロック", message: "!block 1", banErr: errDelivery, reply: "@司会 さん、エラーが発生しました。もう一度試してみてください🔄", wantInError: chatGeneral.id},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newChatRoom(t)
			r.enterTargets()
			r.chat.banErr, r.logs.err = tc.banErr, tc.logErr

			replies, err := r.say(chatModerator, tc.message)

			require.ErrorIs(t, err, errDelivery)
			assert.Contains(t, err.Error(), tc.wantInError, "手動でブロックできるよう、対象のチャンネル ID を含める")
			assert.Equal(t, []string{tc.reply}, replies)
			assert.Empty(t, r.seatOf(chatGeneral))
			assert.Equal(t, chatGeneral.pastSec+10*60, r.user(chatGeneral).TotalStudySec)
		})
	}
}

// commitFailingRepository は、target の書き込みを含むトランザクションだけを、処理をすべて終えた後の確定で失敗させる。
// 順番や回数では選ばないので、前後に別のトランザクションが増えても、狙ったコマンドの書き込みで失敗する。
type commitFailingRepository struct {
	*hookedRepository
	target  string
	written bool
}

func newCommitFailingRepository(repo *hookedRepository, target string, commitErr error) *commitFailingRepository {
	r := &commitFailingRepository{hookedRepository: repo, target: target}
	repo.beforeAttempt = func(int) { r.written = false }
	repo.afterAttempt = func(err error) error {
		if err == nil && r.written {
			return commitErr
		}
		return err
	}
	return r
}

func (r *commitFailingRepository) mark(write string) { r.written = r.written || write == r.target }

func (r *commitFailingRepository) CreateUser(ctx context.Context, tx *firestore.Transaction, userID string, user repository.UserDoc) error {
	r.mark("CreateUser")
	return r.hookedRepository.CreateUser(ctx, tx, userID, user) //nolint:wrapcheck // 本番と同じエラーを返す。
}

func (r *commitFailingRepository) CreateSeat(tx *firestore.Transaction, seat repository.SeatDoc, isMemberSeat bool) error {
	r.mark("CreateSeat")
	return r.hookedRepository.CreateSeat(tx, seat, isMemberSeat) //nolint:wrapcheck // 本番と同じエラーを返す。
}

func (r *commitFailingRepository) UpdateSeat(ctx context.Context, tx *firestore.Transaction, seat repository.SeatDoc, isMemberSeat bool) error {
	r.mark("UpdateSeat")
	return r.hookedRepository.UpdateSeat(ctx, tx, seat, isMemberSeat) //nolint:wrapcheck // 本番と同じエラーを返す。
}

func (r *commitFailingRepository) DeleteSeat(ctx context.Context, tx *firestore.Transaction, seatID int, isMemberSeat bool) error {
	r.mark("DeleteSeat")
	return r.hookedRepository.DeleteSeat(ctx, tx, seatID, isMemberSeat) //nolint:wrapcheck // 本番と同じエラーを返す。
}

// 確定（コミット）に失敗したコマンドは、Firestore に何も残さず、ブロックも記録の送信もせず、エラーを1回だけ返信する。
// 返信の案内どおりに同じ発言をもう一度送ると、失敗がなかったときと同じ返信と保存結果になる。
func TestProcessMessageFailedCommitLeavesNothingAndCanBeRetried(t *testing.T) {
	errCommit := errors.New("synthetic commit failure")
	viewerSeated := func(r *chatRoom) { r.mustSay(chatViewer, "!2 作業 order 1") }
	viewerOnBreak := func(r *chatRoom) {
		viewerSeated(r)
		r.now = r.now.Add(15 * time.Minute)
		r.mustSay(chatViewer, "!break 20")
	}
	registered := func(r *chatRoom) { r.mustSay(chatViewer, "!info") }
	for _, tc := range []struct {
		message, failingWrite string
		user, target          chatUser // target は、保存結果を確かめる人
		prepare               func(r *chatRoom)
		reply, saved          string // 再送の返信と、その後に保存されている内容（席 | 作業区間 | 入退室 | 注文 | 利用者）
		banned                []string
		logs                  int
	}{
		{
			"!1 登録に失敗", "CreateUser", chatViewer, chatViewer, func(*chatRoom) {},
			`@花 さんが作業を始めました🔥（作業内容："登録に失敗"、最大120分、1番席）終わるときは「!out」で退室できます🚪`,
			"1番 work「登録に失敗」 入室12:15 退室14:15 状態12:15-14:15 | なし | 1番 enter-room 12:15 | なし | 累計0秒 本日0秒 既定0分 色なし 入室12:15 退室なし",
			nil, 0,
		},
		{
			"!2 作業 order 1", "CreateSeat", chatViewer, chatViewer, registered,
			`@花 さんが作業を始めました🔥（作業内容："作業"、最大120分、2番席）紅茶の注文を受け付けました🍽（本日1回目）終わるときは「!out」で退室できます🚪`,
			"2番 work「作業」black-tea 入室12:15 退室14:15 状態12:15-14:15 | なし | 2番 enter-room 12:15 | 2番 black-tea 12:15 | 累計0秒 本日0秒 既定0分 色なし 入室12:15 退室なし",
			nil, 0,
		},
		{
			"!4 order 1", "CreateSeat", chatViewer, chatViewer, viewerSeated,
			"@花 さんが席を移動しました🚶 2→4番席「作業」+15分（あと105分で自動退室）紅茶の注文を受け付けました🍽（本日2回目）",
			"4番 work「作業」black-tea 入室12:15 退室14:00 状態12:15-14:00 | 2番 work「作業」12:00-12:15 900秒 | 2番 enter-room 12:00、2番 exit-room 12:15、4番 enter-room 12:15 | 2番 black-tea 12:00、4番 black-tea 12:15 | 累計900秒 本日900秒 既定0分 色なし 入室12:15 退室12:15",
			nil, 0,
		},
		{
			"!in 別の作業 min 200", "UpdateSeat", chatViewer, chatViewer, viewerSeated,
			`@花 さんは2番席に座っています🪑作業内容を"別の作業"に更新しました✍️（2番席）入室時間を200分に変更しました。現在15分入室中、自動退室まで残り185分です⏱️`,
			"2番 work「別の作業」black-tea 入室12:00 退室15:20 状態12:00-15:20 | 2番 work「作業」12:00-12:15 900秒 | 2番 enter-room 12:00 | 2番 black-tea 12:00 | 累計0秒 本日0秒 既定0分 色なし 入室12:00 退室なし",
			nil, 0,
		},
		{
			"!out", "DeleteSeat", chatViewer, chatViewer, viewerSeated,
			"@花 さんが退室しました🚪（+ 15分、2番席）今日の合計 15分",
			"なし | 2番 work「作業」12:00-12:15 900秒 | 2番 enter-room 12:00、2番 exit-room 12:15 | 2番 black-tea 12:00 | 累計900秒 本日900秒 既定0分 色なし 入室12:00 退室12:15",
			nil, 0,
		},
		{
			"!change w 別の作業 m 200", "UpdateSeat", chatViewer, chatViewer, viewerSeated,
			`@花 さん、作業内容を"別の作業"に更新しました✍️（2番席）入室時間を200分に変更しました。現在15分入室中、自動退室まで残り185分です⏱️`,
			"2番 work「別の作業」black-tea 入室12:00 退室15:20 状態12:00-15:20 | 2番 work「作業」12:00-12:15 900秒 | 2番 enter-room 12:00 | 2番 black-tea 12:00 | 累計0秒 本日0秒 既定0分 色なし 入室12:00 退室なし",
			nil, 0,
		},
		{
			"!more 30", "UpdateSeat", chatViewer, chatViewer, viewerSeated,
			"@花 さん、自動退室までの時間を30分延長しました⏱️現在15分入室中、自動退室まで残り135分です⏳",
			"2番 work「作業」black-tea 入室12:00 退室14:30 状態12:00-14:30 | なし | 2番 enter-room 12:00 | 2番 black-tea 12:00 | 累計0秒 本日0秒 既定0分 色なし 入室12:00 退室なし",
			nil, 0,
		},
		{
			"!break", "UpdateSeat", chatViewer, chatViewer, viewerSeated,
			"@花 さんが休憩します☕（最大10分、2番席）",
			"2番 break「作業」black-tea 入室12:00 退室14:00 状態12:15-12:25 | 2番 work「作業」12:00-12:15 900秒 | 2番 enter-room 12:00、2番 start-break 12:15 | 2番 black-tea 12:00 | 累計0秒 本日0秒 既定0分 色なし 入室12:00 退室なし",
			nil, 0,
		},
		{
			"!resume 別の作業", "UpdateSeat", chatViewer, chatViewer, viewerOnBreak,
			"@花 さんが作業を再開します🔥（2番席、自動退室まで90分）",
			"2番 work「別の作業」black-tea 入室12:00 退室14:00 状態12:30-14:00 | 2番 work「作業」12:00-12:15 900秒、2番 break「作業」12:15-12:30 900秒 | 2番 end-break 12:30、2番 enter-room 12:00、2番 start-break 12:15 | 2番 black-tea 12:00 | 累計0秒 本日0秒 既定0分 色なし 入室12:00 退室なし",
			nil, 0,
		},
		{
			"!order 1", "UpdateSeat", chatViewer, chatViewer, viewerSeated,
			"@花 さん、紅茶の注文を受け付けました🍽（本日2回目）",
			"2番 work「作業」black-tea 入室12:00 退室14:00 状態12:00-14:00 | なし | 2番 enter-room 12:00 | 2番 black-tea 12:00、2番 black-tea 12:15 | 累計0秒 本日0秒 既定0分 色なし 入室12:00 退室なし",
			nil, 0,
		},
		{
			"!order -", "UpdateSeat", chatViewer, chatViewer, viewerSeated,
			"@花 さん、食器を下げました🍽️",
			"2番 work「作業」 入室12:00 退室14:00 状態12:00-14:00 | なし | 2番 enter-room 12:00 | 2番 black-tea 12:00 | 累計0秒 本日0秒 既定0分 色なし 入室12:00 退室なし",
			nil, 0,
		},
		{
			"!clear", "UpdateSeat", chatViewer, chatViewer, viewerSeated,
			"@花 さん、作業内容をリセットしました🧹（2番席）",
			"2番 work「」black-tea 入室12:00 退室14:00 状態12:00-14:00 | 2番 work「作業」12:00-12:15 900秒 | 2番 enter-room 12:00 | 2番 black-tea 12:00 | 累計0秒 本日0秒 既定0分 色なし 入室12:00 退室なし",
			nil, 0,
		},
		{
			"!my rank on min 40 color 白", "UpdateSeat", chatViewer, chatViewer, viewerSeated,
			"@花 さん、ランク機能は終了しました。席の色は累計作業時間で変わり、1000時間ごとに★が増えます⭐デフォルト作業時間を40分に設定しました⏱️お気に入りカラーを更新しました🎨（累計作業時間が1000時間を超えるとお気に入りカラーが使えるようになります）",
			"2番 work「作業」black-tea 入室12:00 退室14:00 状態12:00-14:00 | なし | 2番 enter-room 12:00 | 2番 black-tea 12:00 | 累計0秒 本日0秒 既定40分 色#FFF 入室12:00 退室なし",
			nil, 0,
		},
		{
			"!kick 1", "DeleteSeat", chatModerator, chatGeneral, (*chatRoom).enterTargets,
			"@司会 さん、1番席の一般席の人さんを退室させます。@一般席の人 さんが退室しました🚪 （+ 25分、1番席）",
			"なし | 1番 work「一般の作業」12:00-12:25 1500秒 | 1番 enter-room 12:00、1番 exit-room 12:25 | なし | 累計5100秒 本日1500秒 既定0分 色なし 入室12:00 退室12:25",
			nil, 1,
		},
		{
			"/block 1", "DeleteSeat", chatModerator, chatMember, (*chatRoom).enterTargets,
			"@司会 さん、VIP1番席のメンバー席の人さんをブロックします。@メンバー席の人 さんが退室しました🚪 （+ 25分、VIP1番席）",
			"なし | 1番 work「メンバーの作業」12:00-12:25 1500秒 | 1番 enter-room 12:00、1番 exit-room 12:25 | なし | 累計3300秒 本日1500秒 既定0分 色なし 入室12:00 退室12:25",
			[]string{chatMember.id},
			1,
		},
	} {
		t.Run(tc.message, func(t *testing.T) {
			r := newChatRoom(t)
			tc.prepare(r)
			r.now = r.now.Add(15 * time.Minute)
			before := r.snapshot()
			r.app.Repository = newCommitFailingRepository(r.repo, tc.failingWrite, errCommit)

			replies, err := r.say(tc.user, tc.message)

			require.ErrorIs(t, err, errCommit)
			assert.Equal(t, []string{"@" + tc.user.name + " さん、エラーが発生しました。もう一度試してみてください🔄"}, replies)
			assert.Equal(t, before, r.snapshot())
			assert.Empty(t, r.chat.banned)
			assert.Empty(t, r.logs.Alerts())

			r.repo.beforeAttempt, r.repo.afterAttempt = nil, nil
			r.app.Repository = r.repo
			assert.Equal(t, tc.reply, r.mustSay(tc.user, tc.message))
			assert.Equal(t, tc.saved, r.savedOf(tc.target))
			assert.Equal(t, tc.banned, r.chat.banned)
			assert.Len(t, r.logs.Alerts(), tc.logs)
		})
	}
}

// 2人が同じ空席への入室を同時に確定しようとしても、座れるのは1人だけで、もう1人には席が使えないと返信する。
// 2人とも席が空いていると読んでから先へ進めるため、必ず競合する。
func TestProcessMessageSameVacantSeatIsTakenByOneUser(t *testing.T) {
	first := newChatRoom(t)
	first.mustSay(chatGeneral, "!info")
	first.mustSay(chatMember, "!info")
	users := []chatUser{chatGeneral, chatMember}
	rooms := make([]*chatRoom, len(users))
	var bothRead, finished sync.WaitGroup
	bothRead.Add(len(users))
	errs := make([]error, len(users))
	replies := make([][]string, len(users))
	for i := range users {
		repo := &hookedRepository{FirestoreControllerImplements: first.repo.FirestoreControllerImplements}
		var once sync.Once
		repo.afterSeatRead = func() {
			once.Do(func() {
				bothRead.Done()
				bothRead.Wait()
			})
		}
		rooms[i] = &chatRoom{t: t, repo: repo, chat: &failingChatBot{}, logs: &failingLogBot{}, now: first.now}
		rooms[i].app = newRaceApp(repo, first.app.Configs.Constants, func() time.Time { return first.now }).WorkspaceApp
		rooms[i].app.LiveChatBot = rooms[i].chat
	}
	for i, user := range users {
		finished.Go(func() { replies[i], errs[i] = rooms[i].say(user, "!1 同時の作業") })
	}
	finished.Wait()

	winner := 0
	if first.seatOf(users[0]) == "" {
		winner = 1
	}
	loser := 1 - winner
	require.NoError(t, errs[winner])
	require.NoError(t, errs[loser])
	assert.Equal(t, "1番 work「同時の作業」 入室12:00 退室14:00 状態12:00-14:00", first.seatOf(users[winner]))
	assert.Empty(t, first.seatOf(users[loser]))
	assert.Equal(t, []string{fmt.Sprintf("@%s さんが作業を始めました🔥（作業内容：\"同時の作業\"、最大120分、1番席）終わるときは「!out」で退室できます🚪", users[winner].name)}, replies[winner])
	assert.Equal(t, []string{fmt.Sprintf("@%s さん、その番号の席は今は使えません。他の空いている席を選ぶか、「!in」で席を指定せずに入室してください🪑", users[loser].name)}, replies[loser])
	assert.Len(t, readAll[repository.UserActivityDoc](first, repository.UserActivities, repository.TakenAtDocProperty), 1, "入室の記録は座れた人の1件だけ")
}

// 席数を固定値まで減らすと、なくなる席の人だけがそれぞれの名前と作業時間で退室し、次の発言は発言した本人のものとして扱う。
func TestAdjustMaxSeatsFixedShrinkExitsOnlyUsersBeyondLimit(t *testing.T) {
	r := newChatRoom(t)
	r.enterTargets()
	r.mustSay(chatViewer, "!4 花の作業")
	r.now = r.now.Add(5 * time.Minute)
	_, err := r.repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Update(context.Background(), []firestore.Update{
		{Path: repository.DesiredMaxSeatsDocProperty, Value: 2},
		{Path: repository.DesiredMemberMaxSeatsDocProperty, Value: 4},
		{Path: "fixed-max-seats-enabled", Value: true},
	})
	require.NoError(t, err)
	before := len(r.chat.Messages())
	generalSeat, memberSeat := r.seatOf(chatGeneral), r.seatOf(chatMember)

	require.NoError(t, r.app.AdjustMaxSeats(context.Background()))

	messages := r.chat.Messages()[before:]
	require.Len(t, messages, 3)
	assert.Equal(t, "座席数を2に固定します↘ 必要な場合は退出してもらうことがあります。", messages[0])
	assert.ElementsMatch(t, []string{"@司会 さんが退室しました🚪 （+ 15分、3番席）", "@花 さんが退室しました🚪 （+ 5分、4番席）"}, messages[1:])
	assert.Equal(t, chatModerator.pastSec+15*60, r.user(chatModerator).TotalStudySec)
	assert.Equal(t, 5*60, r.user(chatViewer).TotalStudySec)
	assert.Equal(t, generalSeat, r.seatOf(chatGeneral))
	assert.Equal(t, memberSeat, r.seatOf(chatMember))
	constants, err := r.repo.ReadSystemConstantsConfig(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, 2, constants.MaxSeats)
	assert.Equal(t, 4, constants.MemberMaxSeats)

	assert.Contains(t, r.mustSay(chatGeneral, "!out"), "@一般席の人 さんが退室しました🚪（+ 15分、1番席）今日の合計")
}

// 退室の返事の今日の合計・累計・連続日数は、直後の !info と一致する。0時をまたぎ、休憩と席の移動をはさんでも変わらない。
func TestProcessMessageExitTotalsMatchInfoRightAfter(t *testing.T) {
	r := newChatRoom(t)
	r.now = time.Date(2025, 10, 24, 22, 0, 0, 0, timeutil.JapanLocation())
	for _, step := range []struct {
		after          time.Duration
		message, reply string
	}{
		{0, "!1 数学 min 300", ""},
		{30 * time.Minute, "!out", "@花 さんが退室しました🚪（+ 30分、1番席）今日の合計 30分"},
		{0, "!info", "@花 さん ［⏱️本日の作業時間：30分］ ［📊累計作業時間：30分］［🏃連続1日目］"},
		{10 * time.Minute, "!1 数学 min 300", ""},
		{20 * time.Minute, "!out", "@花 さんが退室しました🚪（+ 20分、1番席）今日の合計 50分・累計 50分"},
		{10 * time.Minute, "!1 数学 min 300", ""}, // 23:10
		{20 * time.Minute, "!break 15", ""},     // 23:30
		{10 * time.Minute, "!resume", ""},       // 23:40
		{5 * time.Minute, "!2", ""},             // 23:45
		{40 * time.Minute, "!out", "@花 さんが退室しました🚪（+ 40分、2番席）今日の合計 25分・累計 1時間55分・連続2日目"}, // 0:25
		{0, "!info", "@花 さん ［⏱️本日の作業時間：25分］ ［📊累計作業時間：1時間55分］［🏃連続2日目］"},
	} {
		r.now = r.now.Add(step.after)
		reply := r.mustSay(chatViewer, step.message)
		if step.reply != "" {
			assert.Equal(t, step.reply, reply, step.message)
		}
	}
}

// exitTotalsFromInfo は、!info の返信に出た値から、退室の返事に添えるはずの文を作る。
func exitTotalsFromInfo(t *testing.T, info string) string {
	t.Helper()
	m := regexp.MustCompile(`本日の作業時間：([^］]+)］ ［📊累計作業時間：([^］]+)］［🏃連続(\d+)日目］`).FindStringSubmatch(info)
	require.NotNil(t, m, info)
	short := func(s string) string { return strings.Replace(s, "時間0分", "時間", 1) }
	totals := "今日の合計 " + short(m[1]) + "・累計 " + short(m[2])
	if m[3] != "1" {
		totals += "・連続" + m[3] + "日目"
	}
	return totals
}

// 日付の境目・日次処理・再試行のどれをはさんでも、退室の返事の値は直後の !info と一致する。
func TestProcessMessageExitTotalsMatchInfoAroundMidnightAndRetry(t *testing.T) {
	midnight := time.Date(2025, 10, 25, 0, 0, 0, 0, timeutil.JapanLocation())
	at := func(r *chatRoom, now time.Time, message string) {
		r.now = now
		r.mustSay(chatViewer, message)
	}
	// 前の日に30分の記録がある人にする。
	workedYesterday := func(r *chatRoom) {
		at(r, midnight.Add(-3*time.Hour), "!1 min 300")
		at(r, midnight.Add(-150*time.Minute), "!out")
	}
	reset := func(r *chatRoom) {
		_, err := newDailyResetApp(r.repo, func() time.Time { return r.now }).ResetDailyTotalStudyTime(context.Background())
		require.NoError(r.t, err)
	}
	for _, tt := range []struct {
		name    string
		prepare func(r *chatRoom) // 最後に r.now を、退室する時刻にする
		want    string
	}{
		{"休憩のまま0時をまたぐ", func(r *chatRoom) {
			workedYesterday(r)
			at(r, midnight.Add(-40*time.Minute), "!1 min 300")
			at(r, midnight.Add(-10*time.Minute), "!break 30")
			r.now = midnight.Add(10 * time.Minute)
		}, "今日の合計 0分・累計 1時間・連続2日目"},
		{"日次処理の前", func(r *chatRoom) {
			workedYesterday(r)
			at(r, midnight.Add(time.Minute), "!1 min 300")
			r.now = midnight.Add(21 * time.Minute)
		}, "今日の合計 20分・累計 50分・連続2日目"},
		{"日次処理の後", func(r *chatRoom) {
			workedYesterday(r)
			at(r, midnight.Add(time.Minute), "!1 min 300")
			r.now = midnight.Add(2 * time.Minute)
			reset(r)
			r.now = midnight.Add(21 * time.Minute)
		}, "今日の合計 20分・累計 50分・連続2日目"},
		{"時計のずれで、記録する退室の時刻だけが翌日になる", func(r *chatRoom) {
			workedYesterday(r)
			at(r, midnight.Add(30*time.Second), "!1 min 300")
			r.now = midnight.Add(-10 * time.Second)
		}, "今日の合計 0分・累計 30分"},
		{"再試行で、読んだ値が変わる", func(r *chatRoom) {
			workedYesterday(r)
			at(r, midnight.Add(time.Hour), "!1 min 300")
			r.now = midnight.Add(80 * time.Minute)
			attempts := 0
			seatDeletingAttempt := false
			repo := r.repo
			repo.afterSeatFound = func() { seatDeletingAttempt = true }
			repo.beforeAttempt = func(attempt int) {
				if attempts == 1 && attempt == 2 {
					_, err := repo.FirestoreControllerImplements.FirestoreClient().Collection(repository.USERS).Doc(chatViewer.id).
						Update(context.Background(), []firestore.Update{{Path: "total-study-sec", Value: 7200}})
					assert.NoError(r.t, err)
				}
			}
			repo.afterAttempt = func(err error) error {
				if err == nil && seatDeletingAttempt && attempts == 0 {
					attempts++
					return status.Error(codes.Aborted, "synthetic contention")
				}
				return err
			}
			r.t.Cleanup(func() { assert.Equal(r.t, 1, attempts, "退室が再試行されている") })
		}, "今日の合計 20分・累計 2時間20分・連続2日目"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newChatRoom(t)
			r.t = t
			tt.prepare(r)

			exit := r.mustSay(chatViewer, "!out")
			info := r.mustSay(chatViewer, "!info")

			assert.True(t, strings.HasSuffix(exit, tt.want), exit)
			assert.True(t, strings.HasSuffix(exit, "）"+exitTotalsFromInfo(t, info)), "%s / %s", exit, info)
		})
	}
}

// 席の移動も退室として記録するので、初めての入室で席を移った人には、最初の !out でも累計を添える。
func TestProcessMessageFirstOutAfterSeatMoveShowsTotal(t *testing.T) {
	r := newChatRoom(t)
	r.mustSay(chatViewer, "!1 min 300")
	r.now = r.now.Add(10 * time.Minute)
	r.mustSay(chatViewer, "!2")
	r.now = r.now.Add(20 * time.Minute)

	assert.Equal(t, "@花 さんが退室しました🚪（+ 20分、2番席）今日の合計 30分・累計 30分", r.mustSay(chatViewer, "!out"))
}
