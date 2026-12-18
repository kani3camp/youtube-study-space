package workspaceapp

import (
	"context"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/moderatorbot"
	mock_moderatorbot "app.modules/core/moderatorbot/mocks"
	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

// moderationRun は、!kick / !block を、トランザクションを2回試行する条件で実行した結果。
type moderationRun struct {
	replies    []string
	logs       []string
	banned     []string
	deletedIn  []int // 席を削除した試行の番号
	commandErr error
}

// runModerationWithSeatSequence は、!kick / !block のトランザクションを2回試行させる（1回目は競合で中断された扱い）。
// seatAt は試行番号（1始まり）ごとの席の状態で、nil は空席。
func runModerationWithSeatSequence(t *testing.T, kick bool, isMemberSeat bool, seatAt func(attempt int) *repository.SeatDoc) moderationRun {
	t.Helper()
	require.NoError(t, i18n.LoadLocaleFolderFS())
	ctrl := gomock.NewController(t)
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	const seatID = 4

	var attempt int
	var run moderationRun
	mockDB := mock_repository.NewMockRepository(ctrl)
	mockDB.EXPECT().FirestoreClient().Return(retryingDBClient(ctrl, 2, &attempt)).AnyTimes()
	mockDB.EXPECT().ReadSeat(gomock.Any(), gomock.Any(), seatID, isMemberSeat).DoAndReturn(
		func(context.Context, *firestore.Transaction, int, bool) (repository.SeatDoc, error) {
			seat := seatAt(attempt)
			if seat == nil {
				return repository.SeatDoc{}, status.Error(codes.NotFound, "")
			}
			return *seat, nil
		}).AnyTimes()
	mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), gomock.Any()).Return(repository.ConstantsConfigDoc{MaxSeats: 10, MemberMaxSeats: 10}, nil).AnyTimes()
	mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), gomock.Any()).Return(repository.UserDoc{}, nil).AnyTimes()
	mockDB.EXPECT().ReadWorkStateSegmentsBySessionID(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	mockDB.EXPECT().DeleteSeat(gomock.Any(), gomock.Any(), seatID, isMemberSeat).DoAndReturn(
		func(context.Context, *firestore.Transaction, int, bool) error {
			run.deletedIn = append(run.deletedIn, attempt)
			return nil
		}).AnyTimes()
	mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	mockDB.EXPECT().UpdateUserLastExitedDate(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	mockDB.EXPECT().UpdateUserTotalTime(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	bot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	bot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, message string) error {
		run.replies = append(run.replies, message)
		return nil
	}).AnyTimes()
	bot.EXPECT().BanUser(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, userID string) error {
		run.banned = append(run.banned, userID)
		return nil
	}).AnyTimes()
	logBot := mock_moderatorbot.NewMockMessageBot(ctrl)
	logBot.EXPECT().SendMessage(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, message string) error {
		run.logs = append(run.logs, message)
		return nil
	}).AnyTimes()

	app := &WorkspaceApp{
		Configs:                         &Configs{},
		Repository:                      mockDB,
		LiveChatBot:                     bot,
		alertOwnerBot:                   moderatorbot.DummyMessageBot{},
		logModeratorsBot:                logBot,
		ProcessedUserID:                 "moderator",
		ProcessedUserDisplayName:        "モデレーター",
		ProcessedUserIsModeratorOrOwner: true,
		nowFunc:                         func() time.Time { return fixedNow },
	}
	if kick {
		run.commandErr = app.Kick(context.Background(), &utils.KickOption{SeatID: seatID, IsTargetMemberSeat: isMemberSeat})
	} else {
		run.commandErr = app.Block(context.Background(), &utils.BlockOption{SeatID: seatID, IsTargetMemberSeat: isMemberSeat})
	}
	return run
}

func seatOf(now time.Time, userID, sessionID string) *repository.SeatDoc {
	seat := blockTestSeat(now)
	seat.UserID = userID
	seat.UserDisplayName = userID + "さん"
	seat.SessionID = sessionID
	return &seat
}

// トランザクションが競合でやり直される間に席の人が入れ替わっても、指定した時点の人以外は、退室もブロックもされない。
func TestKickAndBlock_DoNotActOnSomeoneWhoTookTheSeatDuringRetry(t *testing.T) {
	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	first := seatOf(now, "first-user", "session-1")
	second := seatOf(now, "second-user", "session-2")
	sameUserNewSession := seatOf(now, "first-user", "session-3")

	tests := []struct {
		name   string
		seatAt func(attempt int) *repository.SeatDoc
	}{
		{"別の人が座った", func(a int) *repository.SeatDoc { return map[int]*repository.SeatDoc{1: first, 2: second}[a] }},
		{"同じ人が座り直した（別の入室）", func(a int) *repository.SeatDoc {
			return map[int]*repository.SeatDoc{1: first, 2: sameUserNewSession}[a]
		}},
		{"退室して空席になった", func(a int) *repository.SeatDoc { return map[int]*repository.SeatDoc{1: first, 2: nil}[a] }},
		{"空席だった席に座った", func(a int) *repository.SeatDoc { return map[int]*repository.SeatDoc{1: nil, 2: second}[a] }},
	}
	for _, command := range []struct {
		name string
		kick bool
	}{{"!kick", true}, {"!block", false}} {
		for _, member := range []bool{false, true} {
			for _, tt := range tests {
				name := command.name + "/" + tt.name
				if member {
					name = "メンバー席/" + name
				}
				t.Run(name, func(t *testing.T) {
					run := runModerationWithSeatSequence(t, command.kick, member, tt.seatAt)

					require.NoError(t, run.commandErr)
					assert.Empty(t, run.banned, "席が入れ替わったら、YouTube のブロックはしない")
					assert.Empty(t, run.logs, "席が入れ替わったら、モデレーターへの記録もしない")
					for _, attempt := range run.deletedIn {
						assert.NotEqual(t, 2, attempt, "やり直しの試行では、席を退室させない")
					}
					require.Len(t, run.replies, 1)
					assert.Contains(t, run.replies[0], "入れ替わった")
					assert.NotContains(t, run.replies[0], "退室しました")
				})
			}
		}
	}
}

// 席の人が変わらなければ、やり直しがあっても、指定した時点の人に1回だけ行う。
func TestKickAndBlock_ActOnTheSameOccupantAfterRetry(t *testing.T) {
	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	seat := seatOf(now, "target-user", "session-1")
	for _, command := range []struct {
		name       string
		kick       bool
		wantBanned []string
	}{{"!kick", true, nil}, {"!block", false, []string{"target-user"}}} {
		t.Run(command.name, func(t *testing.T) {
			run := runModerationWithSeatSequence(t, command.kick, false, func(int) *repository.SeatDoc { return seat })

			require.NoError(t, run.commandErr)
			assert.Equal(t, command.wantBanned, run.banned)
			assert.Len(t, run.logs, 1)
			require.Len(t, run.replies, 1)
			assert.Contains(t, run.replies[0], "退室しました")
		})
	}
}

// 記録と返信は、メンバー席を「VIP4」のように、返信と同じ呼び方で書く。
func TestKickAndBlock_ModeratorLogUsesTheSameSeatNameAsTheReply(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	seat := seatOf(now, "target-user", "session-1")
	vipName := i18nmsg.CommonVipSeatId(4)
	for _, command := range []struct {
		name string
		kick bool
		verb string
	}{{"!kick", true, "kickしました"}, {"!block", false, "blockしました"}} {
		for _, member := range []bool{true, false} {
			wantName := "4"
			if member {
				wantName = vipName
			}
			t.Run(command.name+map[bool]string{true: "/メンバー席", false: "/一般席"}[member], func(t *testing.T) {
				run := runModerationWithSeatSequence(t, command.kick, member, func(int) *repository.SeatDoc { return seat })

				require.NoError(t, run.commandErr)
				require.Len(t, run.logs, 1)
				assert.Contains(t, run.logs[0], wantName+"番席のユーザーを"+command.verb)
				require.Len(t, run.replies, 1)
				assert.Contains(t, run.replies[0], wantName+"番席")
			})
		}
	}
}
