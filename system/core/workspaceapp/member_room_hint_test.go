package workspaceapp

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/entrytime"
	"app.modules/core/i18n"
	"app.modules/core/repository"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/usecase"
	"app.modules/core/youtubebot"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

const (
	memberRoomHintJA     = "メンバーの方は、空きがあれば「/in」でメンバー限定ルームにも座れます🍀"
	memberRoomEntryReply = "@テストユーザー さんが作業を始めました🔥（最大120分、1番席）"
)

// newMemberRoomHintTestApp は、メンバーが1番席（一般席・メンバー席）へ新しく入室できる App を作る。
// トランザクションは2回試行される。createSeatErr は席の作成の結果。
func newMemberRoomHintTestApp(t *testing.T, lastEntered time.Time, createSeatErr error) (*WorkspaceApp, *[]string) {
	t.Helper()
	app, mockDB, replies := newTimeReadingTestApp(t, gomock.NewController(t), repository.UserDoc{IsContinuousActive: true, LastEntered: lastEntered})
	notFound := status.Error(codes.NotFound, "")
	mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(repository.SeatDoc{}, notFound).AnyTimes()
	mockDB.EXPECT().ReadSeat(gomock.Any(), gomock.Any(), 1, gomock.Any()).Return(repository.SeatDoc{}, notFound).AnyTimes()
	mockDB.EXPECT().ReadSeatLimitsWHITEListWithSeatIDAndUserID(gomock.Any(), 1, gomock.Any(), gomock.Any()).
		Return([]repository.SeatLimitDoc{{SeatID: 1, UserID: app.ProcessedUserID, Until: app.currentTime().Add(60 * 24 * time.Hour)}}, nil).AnyTimes()
	mockDB.EXPECT().ReadSeatLimitsBLACKListWithSeatIDAndUserID(gomock.Any(), 1, gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	mockDB.EXPECT().UpdateUserLastEnteredDate(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	mockDB.EXPECT().UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	mockDB.EXPECT().CreateSeat(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(*firestore.Transaction, repository.SeatDoc, bool) error { return createSeatErr }).AnyTimes()

	app.Configs.Constants.YoutubeMembershipEnabled = true
	app.ProcessedUserIsMember = true
	return app, replies
}

func pastEntry() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) }

func enterSeatOne(isMemberSeat bool, workName string) *utils.InOption {
	return &utils.InOption{
		IsSeatIDSet: true, SeatID: 1, IsMemberSeat: isMemberSeat,
		MinWorkOrderOption: &utils.MinWorkOrderOption{IsWorkNameSet: workName != "", WorkName: workName},
	}
}

func takeReplies(replies *[]string) []string {
	taken := *replies
	*replies = nil
	return taken
}

func TestMemberRoomHint_AppearsOnlyWhenAMemberNewlyEntersAGeneralSeat(t *testing.T) {
	tests := []struct {
		name         string
		setup        func(app *WorkspaceApp)
		isMemberSeat bool
		want         string
	}{
		{name: "メンバーが一般席へ入室", want: memberRoomEntryReply + memberRoomHintJA},
		{name: "メンバーでない人", setup: func(app *WorkspaceApp) { app.ProcessedUserIsMember = false }, want: memberRoomEntryReply},
		{name: "モデレーターか配信のオーナー", setup: func(app *WorkspaceApp) { app.ProcessedUserIsModeratorOrOwner = true }, want: memberRoomEntryReply},
		{name: "メンバーシップ機能がオフ", setup: func(app *WorkspaceApp) { app.Configs.Constants.YoutubeMembershipEnabled = false }, want: memberRoomEntryReply},
		{name: "メンバー席へ入室", isMemberSeat: true, want: "@テストユーザー さんが作業を始めました🔥（最大120分、VIP1番席）"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, replies := newMemberRoomHintTestApp(t, pastEntry(), nil)
			if tt.setup != nil {
				tt.setup(app)
			}
			require.NoError(t, app.In(t.Context(), enterSeatOne(tt.isMemberSeat, "")))
			assert.Equal(t, []string{tt.want}, *replies)
		})
	}
}

func TestMemberRoomHint_FailedEntryDoesNotShowOrConsumeIt(t *testing.T) {
	app, replies := newMemberRoomHintTestApp(t, pastEntry(), errors.New("synthetic write failure"))
	require.Error(t, app.In(t.Context(), enterSeatOne(false, "")))
	require.Len(t, *replies, 1)
	assert.NotContains(t, (*replies)[0], memberRoomHintJA)
	assert.True(t, app.memberRoomHints.tryAcquire(app.ProcessedUserID, app.currentTime()), "次の入室で出せる")
}

func TestMemberRoomHint_IsShownAgainAfterThirtyDays(t *testing.T) {
	app, replies := newMemberRoomHintTestApp(t, pastEntry(), nil)
	start := app.currentTime()
	now := start
	app.nowFunc = func() time.Time { return now }
	enter := func() string {
		require.NoError(t, app.In(t.Context(), enterSeatOne(false, "")))
		posts := takeReplies(replies)
		require.Len(t, posts, 1)
		return posts[0]
	}

	assert.Equal(t, memberRoomEntryReply+memberRoomHintJA, enter())
	now = start.Add(30*24*time.Hour - time.Nanosecond)
	assert.Equal(t, memberRoomEntryReply, enter(), "30日未満")
	app.ProcessedUserID = "other-user"
	assert.True(t, app.memberRoomHints.tryAcquire(app.ProcessedUserID, now), "別の人の間隔には影響しない")
	app.ProcessedUserID = "test-user"
	now = start.Add(30 * 24 * time.Hour)
	assert.Equal(t, memberRoomEntryReply+memberRoomHintJA, enter(), "ちょうど30日")
}

// ほかの案内が付く入室では譲り、間隔も消費しないので、次の入室で出る。
func TestMemberRoomHint_YieldsToOtherHints(t *testing.T) {
	tests := []struct {
		name        string
		lastEntered time.Time
		workName    string
		reading     *entrytime.Reading
	}{
		{name: "初めての入室の退室案内"},
		{name: "時間の読み取り", lastEntered: pastEntry(), workName: "漢検 35分", reading: &entrytime.Reading{Minutes: 35, WorkName: "漢検", Expression: "35分"}},
		{name: "席番号のつもりの作業名", lastEntered: pastEntry(), workName: "117"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, replies := newMemberRoomHintTestApp(t, tt.lastEntered, nil)
			require.NoError(t, app.enterOrMoveSeat(t.Context(), enterSeatOne(false, tt.workName), nil, tt.reading))
			require.Len(t, *replies, 1)
			assert.NotContains(t, (*replies)[0], memberRoomHintJA)
			assert.True(t, app.memberRoomHints.tryAcquire(app.ProcessedUserID, app.currentTime()), "次の入室で出せる")
		})
	}
}

func TestMemberRoomHint_NeverAddsASecondPost(t *testing.T) {
	reply := func(workName string) string {
		return "@テストユーザー さんが作業を始めました🔥（作業内容：\"" + workName + "\"、最大120分、1番席）"
	}
	fits := youtubebot.MaxLiveChatMessageLength - utf8.RuneCountInString(reply("")+memberRoomHintJA)
	for _, tt := range []struct {
		length   int
		wantHint bool
	}{{fits, true}, {fits + 1, false}} {
		t.Run(fmt.Sprintf("作業名%d文字", tt.length), func(t *testing.T) {
			app, replies := newMemberRoomHintTestApp(t, pastEntry(), nil)
			workName := strings.Repeat("簿", tt.length)
			require.NoError(t, app.In(t.Context(), enterSeatOne(false, workName)))
			want := reply(workName)
			if tt.wantHint {
				want += memberRoomHintJA
				assert.Equal(t, youtubebot.MaxLiveChatMessageLength, utf8.RuneCountInString(want))
			}
			assert.Equal(t, []string{want}, *replies)
			assert.Equal(t, !tt.wantHint, app.memberRoomHints.tryAcquire(app.ProcessedUserID, app.currentTime()), "出さなければ間隔を消費しない")
		})
	}
}

func TestMemberRoomHint_LogsOnlyTheNumberOfPostedHints(t *testing.T) {
	const privateName = "PRIVATE_MEMBER_NAME_097"
	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	app, _ := newMemberRoomHintTestApp(t, pastEntry(), nil)
	app.ProcessedUserDisplayName = privateName
	var postErr error
	bot := mock_youtubebot.NewMockLiveChatBot(gomock.NewController(t))
	bot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).DoAndReturn(func(any, string) error { return postErr }).AnyTimes()
	app.LiveChatBot = bot
	enter := func() {
		app.memberRoomHints.lastByUser = nil
		require.NoError(t, app.In(t.Context(), enterSeatOne(false, "")), "案内の投稿の成否は入室の結果を変えない")
	}

	enter()
	postErr = errors.New("synthetic post failure")
	enter()
	postErr = nil
	enter()
	app.memberRoomHints.recordPosted(t.Context())

	var counts []string
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, "member room hint posted") {
			assert.NotContains(t, line, "test-user")
			assert.NotContains(t, line, privateName)
			_, count, _ := strings.Cut(strings.TrimSpace(line), `"posted_since_start":`)
			counts = append(counts, count)
		}
	}
	assert.Equal(t, []string{"1}", "2}", "3}"}, counts, "投稿に失敗した回は数えない")
}

func TestMemberRoomHint_IgnoresSeatMoves(t *testing.T) {
	app, _ := newMemberRoomHintTestApp(t, pastEntry(), nil)
	for name, event := range map[string]usecase.Event{
		"一般席の中の移動":   usecase.SeatMoved{FromSeatID: 1, ToSeatID: 2},
		"メンバー席から一般席": usecase.SeatMoved{FromSeatID: 1, FromIsMemberSeat: true, ToSeatID: 2},
	} {
		assert.Empty(t, app.takeMemberRoomHint(usecase.Result{Events: []usecase.Event{event}}, ""), name)
	}
	assert.Empty(t, app.takeMemberRoomHint(usecase.Result{}, ""), "座っている席での更新や、使えない席の指定")
}

func TestMemberRoomHint_TextInEveryLocale(t *testing.T) {
	app, _ := newMemberRoomHintTestApp(t, pastEntry(), nil)
	t.Cleanup(func() { i18n.SetDefaultLanguage(i18n.LanguageJA) })
	entered := usecase.Result{Events: []usecase.Event{usecase.SeatEntered{SeatID: 1}}}
	for lang, want := range map[i18n.Language]string{
		i18n.LanguageJA: memberRoomHintJA,
		i18n.LanguageKO: "멤버십 회원은 빈자리가 있으면 「/in」 명령어로 멤버 전용 좌석에도 앉을 수 있습니다🍀",
	} {
		i18n.SetDefaultLanguage(lang)
		app.memberRoomHints.lastByUser = nil
		assert.Equal(t, want, app.takeMemberRoomHint(entered, ""))
	}
}

func TestMemberRoomHints_ConcurrentCallsAllowOnePerUser(t *testing.T) {
	var hints memberRoomHints
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	const users, callsPerUser = 20, 20
	var acquired [users]atomic.Int32
	var wg sync.WaitGroup
	for i := range users * callsPerUser {
		wg.Go(func() {
			user := i % users
			if hints.tryAcquire(fmt.Sprintf("user_%d", user), now) {
				acquired[user].Add(1)
				hints.recordPosted(t.Context())
			}
		})
	}
	wg.Wait()
	for user := range acquired {
		assert.Equal(t, int32(1), acquired[user].Load(), "user_%d", user)
	}
	assert.Equal(t, users, hints.posted)
}

func TestMemberRoomHints_BoundsRememberedUsers(t *testing.T) {
	var hints memberRoomHints
	start := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	for i := range maxMemberRoomHintUsers {
		require.True(t, hints.tryAcquire(fmt.Sprintf("user_%d", i), start.Add(time.Duration(i)*time.Second)))
	}
	assert.False(t, hints.tryAcquire("newcomer", start.Add(time.Hour)), "上限の間は新しい人に出さない")
	assert.False(t, hints.tryAcquire("user_0", start.Add(time.Hour)), "上限でも30日の間隔を守る")
	assert.Len(t, hints.lastByUser, maxMemberRoomHintUsers)

	assert.True(t, hints.tryAcquire("newcomer", start.Add(memberRoomHintInterval)), "期限を過ぎた人の分が空く")
	assert.Len(t, hints.lastByUser, maxMemberRoomHintUsers)
	assert.NotContains(t, hints.lastByUser, "user_0")
}
