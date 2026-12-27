//go:build integration

package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/internal/integrationtest"
)

// requireModeratorLog は、モデレーターへの記録が1件で、全文が決まった項目だけであることを確かめる。
// 席番号・作業名や、席から外したかどうかは、プライバシーポリシーの一覧にない項目なので書かない。
func requireModeratorLog(t *testing.T, logs []string, detected, word, userID, displayName, message string, at time.Time) {
	t.Helper()
	assert.Equal(t, []string{detected + "禁止ワードを検出、ユーザーをブロックしました。" +
		"\n禁止ワード: `" + word + "`" +
		"\nチャンネル名: `" + displayName + "`" +
		"\nチャンネルURL: https://youtube.com/channel/" + userID +
		"\nチャット内容: `" + message + "`" +
		"\n日時: " + at.String()}, logs)
}

const (
	unwantedInChat = "荒らし"
	unwantedInName = "一般席|メンバー席"
)

var unwantedWords = NewNGWordConfig([]string{unwantedInChat}, []string{unwantedInName}, nil, nil)

// seatedRoom は、一般席とメンバー席に1人ずつ、一般席3番に司会が座って10分たった部屋を作る。
// 入室の後に NG ワードを効かせるので、表示名が NG ワードに当たる人も座っている。
func seatedRoom(t *testing.T, ngWords NGWordConfig) *chatRoom {
	t.Helper()
	r := newChatRoom(t)
	r.enterTargets()
	r.ngWords = ngWords
	return r
}

// NG ワードで自動的にブロックした人は、席からも外す。記録は、本人が同じ時刻に !out したときと同じにする。
// ライブチャットには何も投稿しない。ほかの人の席と記録は変えない。
func TestProcessMessageUnwantedWordExitsSeatWithSameRecordsAsOut(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	onlyChat := NewNGWordConfig([]string{unwantedInChat}, nil, nil, nil)
	onlyName := NewNGWordConfig(nil, []string{unwantedInName}, nil, nil)
	for _, tc := range []struct {
		name, message, detected, word string
		ngWords                       NGWordConfig
		target, other                 chatUser
		onBreak                       bool
	}{
		{"発言/一般席", "荒らしの発言", "発言から", unwantedInChat, onlyChat, chatGeneral, chatMember, false},
		{"発言/メンバー席", "荒らしの発言", "発言から", unwantedInChat, onlyChat, chatMember, chatGeneral, false},
		{"発言/休憩中", "荒らしの発言", "発言から", unwantedInChat, onlyChat, chatGeneral, chatMember, true},
		{"チャンネル名/一般席", "こんにちは", "チャンネル名から", unwantedInName, onlyName, chatGeneral, chatMember, false},
		{"チャンネル名/メンバー席", "こんにちは", "チャンネル名から", unwantedInName, onlyName, chatMember, chatGeneral, false},
		{"通報に書き写した人", "!report 荒らしがいます", "発言から", unwantedInChat, onlyChat, chatGeneral, chatMember, false},
		{"退室のコマンド", "!out 荒らし", "発言から", unwantedInChat, onlyChat, chatGeneral, chatMember, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prepare := func() *chatRoom {
				r := seatedRoom(t, NGWordConfig{})
				if tc.onBreak {
					r.mustSay(tc.target, "!break 20")
					r.now = r.now.Add(5 * time.Minute)
				}
				return r
			}
			reference := prepare()
			reference.mustSay(tc.target, "!out")
			want := reference.savedOf(tc.target)
			require.True(t, strings.HasPrefix(want, "なし | "), want)

			r := prepare()
			r.ngWords = tc.ngWords
			moderatorSaved, otherSaved := r.savedOf(chatModerator), r.savedOf(tc.other)

			replies, err := r.say(tc.target, tc.message)

			require.NoError(t, err)
			assert.Empty(t, replies, "ブロックも退室も、ライブチャットには流さない")
			assert.Equal(t, want, r.savedOf(tc.target))
			assert.Equal(t, []string{tc.target.id}, r.chat.banned)
			assert.Equal(t, moderatorSaved, r.savedOf(chatModerator))
			assert.Equal(t, otherSaved, r.savedOf(tc.other))
			requireModeratorLog(t, r.logs.Alerts(), tc.detected, tc.word, tc.target.id, tc.target.name, tc.message, r.now)
			assert.Empty(t, r.app.alertOwnerBot.(*recordingAlertBot).Alerts())
		})
	}
}

// 座っていない人は、今までどおりブロックだけをする。登録していない人の文書も作らない。
func TestProcessMessageUnwantedWordFromUnseatedUserOnlyBans(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	r := seatedRoom(t, unwantedWords)
	before := r.snapshot()

	replies, err := r.say(chatViewer, "荒らしの発言")

	require.NoError(t, err)
	assert.Empty(t, replies)
	assert.Equal(t, before, r.snapshot())
	assert.Equal(t, []string{chatViewer.id}, r.chat.banned)
	requireModeratorLog(t, r.logs.Alerts(), "発言から", unwantedInChat, chatViewer.id, chatViewer.name, "荒らしの発言", r.now)
	assert.Empty(t, r.app.alertOwnerBot.(*recordingAlertBot).Alerts())
}

// 退室とブロックは、片方に失敗しても、もう片方を行う。退室に失敗したときは、席も記録も元のまま残す。
// 失敗はオーナーへ1通で知らせる。
func TestProcessMessageUnwantedWordPartialFailures(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	errExit, errBan := errors.New("synthetic commit failure"), errors.New("synthetic ban failure")
	const exited = "なし | 1番 work「一般の作業」12:00-12:10 600秒 | 1番 enter-room 12:00、1番 exit-room 12:10 | なし | 累計4200秒 本日600秒 既定0分 色なし 入室12:00 退室12:10"
	for _, tc := range []struct {
		name            string
		exitErr, banErr error
		owner           []string
		notOwner        []string
	}{
		{name: "退室だけ失敗", exitErr: errExit, owner: []string{errExit.Error(), "席から外せなかった可能性があります"}, notOwner: []string{"ブロックできませんでした"}},
		{name: "ブロックだけ失敗", banErr: errBan, owner: []string{errBan.Error(), "ブロックできませんでした", "席からは外しました"}, notOwner: []string{"席から外せなかった可能性があります"}},
		{name: "両方失敗", exitErr: errExit, banErr: errBan, owner: []string{errExit.Error(), errBan.Error(), "席から外せなかった可能性があります", "ブロックできませんでした"}, notOwner: []string{"席からは外しました"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := seatedRoom(t, unwantedWords)
			r.chat.banErr = tc.banErr
			before := r.snapshot()
			if tc.exitErr != nil {
				r.app.Repository = newCommitFailingRepository(r.repo, "DeleteSeat", tc.exitErr)
			}

			replies, err := r.say(chatGeneral, "荒らしの発言")

			require.NoError(t, err)
			assert.Empty(t, replies)
			assert.Equal(t, []string{chatGeneral.id}, r.chat.banned, "退室に失敗しても、ブロックは行う")
			if tc.exitErr != nil {
				assert.Equal(t, before, r.snapshot(), "席だけ、記録だけが変わることはない")
			} else {
				assert.Equal(t, exited, r.savedOf(chatGeneral))
			}
			if tc.banErr != nil {
				assert.Empty(t, r.logs.Alerts(), "ブロックしたという記録は残さない")
			} else {
				requireModeratorLog(t, r.logs.Alerts(), "発言から", unwantedInChat, chatGeneral.id, chatGeneral.name, "荒らしの発言", r.now)
			}
			notices := r.app.alertOwnerBot.(*recordingAlertBot).Alerts()
			require.Len(t, notices, 1)
			for _, want := range append(tc.owner, chatGeneral.id) {
				assert.Contains(t, notices[0], want)
			}
			for _, unwanted := range append(tc.notOwner, chatGeneral.name, "一般の作業", "荒らし") {
				assert.NotContains(t, notices[0], unwanted)
			}

			// 同じ人の発言がもう一度 NG ワードに当たれば、残っている席から外す。外し終えた席の記録は増えない。
			r.repo.beforeAttempt, r.repo.afterAttempt, r.app.Repository, r.chat.banErr = nil, nil, r.repo, nil
			_, err = r.say(chatGeneral, "また荒らしの発言")
			require.NoError(t, err)
			assert.Equal(t, exited, r.savedOf(chatGeneral))
			assert.Len(t, r.chat.banned, 2)
		})
	}
}

// トランザクションが競合でやり直されても、記録・ブロック・モデレーターへの記録は1回だけ。
// 続けて届いた同じ人の発言では、席も記録も変わらない。
func TestProcessMessageUnwantedWordRetriedAndRepeated(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	r := seatedRoom(t, unwantedWords)
	attempts := 0
	r.repo.afterAttempt = func(err error) error {
		attempts++
		if err == nil && attempts == 1 {
			return status.Error(codes.Aborted, "synthetic contention")
		}
		return err
	}

	_, err := r.say(chatMember, "荒らしの発言")

	require.NoError(t, err)
	require.Equal(t, 2, attempts)
	r.repo.afterAttempt = nil
	saved := r.savedOf(chatMember)
	assert.Equal(t, "なし | 1番 work「メンバーの作業」12:00-12:10 600秒 | 1番 enter-room 12:00、1番 exit-room 12:10 | なし | 累計2400秒 本日600秒 既定0分 色なし 入室12:00 退室12:10", saved)
	assert.Len(t, r.chat.banned, 1)
	assert.Len(t, r.logs.Alerts(), 1)

	r.ngWords = NewNGWordConfig([]string{"荒らし"}, nil, nil, nil)
	r.now = r.now.Add(time.Minute)
	for _, message := range []string{"/1 戻ります", "/out", "荒らしの発言"} {
		replies, err := r.say(chatMember, message)
		require.NoError(t, err)
		assert.Empty(t, replies)
	}
	assert.Equal(t, saved, r.savedOf(chatMember))
	assert.Len(t, r.chat.banned, 2, "NG ワードに当たった発言だけ、もう一度ブロックを試みる")
}

// 1人が両方のルームに座っている異常な状態では、どちらの席も記録も変えずに知らせる。ブロックは行う。
func TestProcessMessageUnwantedWordKeepsRecordsWhenSeatedInBothRooms(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	r := seatedRoom(t, unwantedWords)
	seat := seatsOfUser(t, r.repo.FirestoreControllerImplements, chatGeneral.id)[0]
	seat.SeatID = 2
	createSeat(t, r.repo.FirestoreControllerImplements, seat, true)
	before := r.snapshot()

	_, err := r.say(chatGeneral, "荒らしの発言")

	require.NoError(t, err)
	assert.Equal(t, before, r.snapshot())
	assert.Equal(t, []string{chatGeneral.id}, r.chat.banned)
	assert.Len(t, r.logs.Alerts(), 1)
	assert.Len(t, r.app.alertOwnerBot.(*recordingAlertBot).Alerts(), 1)
}

// 席から外す処理が、自動退室・本人の退室・長時間入室制限の席移動と重なっても、退室と作業時間の記録は1回だけで、席に残らない。
func TestUnwantedWordExitRaces(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	nowFunc := func() time.Time { return now }
	ctx := context.Background()
	for _, interrupt := range []struct {
		name      string
		expired   bool
		interrupt func(app raceApp, snapshot repository.SeatDoc) error
	}{
		{"自動退室", true, func(app raceApp, _ repository.SeatDoc) error { return app.OrganizeDBAutoExit(ctx, false) }},
		{"本人の退室", false, func(app raceApp, snapshot repository.SeatDoc) error {
			app.SetProcessedUser(snapshot.UserID, snapshot.UserDisplayName, "", false, false, false)
			return app.Out(ctx)
		}},
		{"長時間入室制限の席移動", false, func(app raceApp, snapshot repository.SeatDoc) error {
			return app.OrganizeDBForceMove(ctx, []repository.SeatDoc{snapshot}, false)
		}},
	} {
		for _, order := range []raceOrder{interruptFirst, operationFirst} {
			t.Run(fmt.Sprintf("%s/%s", interrupt.name, map[raceOrder]string{interruptFirst: "割り込みが先", operationFirst: "ブロックが先"}[order]), func(t *testing.T) {
				seat := longSittingSeat(now, 1)
				if interrupt.expired {
					seat.Until = now.Add(-time.Minute)
					seat.CurrentStateUntil = seat.Until
				}
				f := newSystemSeatMoveFixture(t, raceConstants, seat)
				snapshot, err := f.repo.ReadSeat(ctx, nil, seat.SeatID, false)
				require.NoError(t, err)
				chat, logs := &failingChatBot{}, &recordingAlertBot{}
				var blockApp, otherApp raceApp

				runSeatRace(t, f.repo, order, func(repo repository.Repository) error {
					blockApp = newRaceApp(repo, raceConstants, nowFunc)
					blockApp.LiveChatBot, blockApp.logModeratorsBot = chat, logs
					return blockApp.ProcessMessage(ctx, unwantedWords, "荒らしの発言", seat.UserID, seat.UserDisplayName, "", false, false, false)
				}, func(repo repository.Repository) error {
					otherApp = newRaceApp(repo, raceConstants, nowFunc)
					return interrupt.interrupt(otherApp, snapshot)
				})

				assert.Empty(t, seatsOfUser(t, f.repo, seat.UserID))
				assert.Equal(t, 1, countDocsOfUser(t, f.repo, repository.WorkSegments, seat.UserID))
				user, err := f.repo.ReadUser(ctx, nil, seat.UserID)
				require.NoError(t, err)
				assert.Equal(t, int(now.Sub(seat.EnteredAt).Seconds()), user.TotalStudySec, "作業時間は1回だけ加算される")
				assert.Equal(t, []string{seat.UserID}, chat.banned)
				assert.Empty(t, chat.Messages())
				assert.Empty(t, blockApp.alerts.Alerts())
				assert.Empty(t, otherApp.alerts.Alerts())
				requireModeratorLog(t, logs.Alerts(), "発言から", unwantedInChat, seat.UserID, seat.UserDisplayName, "荒らしの発言", now)
			})
		}
	}
}
