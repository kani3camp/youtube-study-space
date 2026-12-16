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
	"app.modules/core/moderatorbot"
	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

// 休憩中に席を移動しても、休憩の終了予定は自動退室予定（Until）を超えず、Until は延びない。
// 作業中の移動では、CurrentStateUntil は常に Until と一致する。
func TestIn_MoveKeepsBreakEndWithinExit(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	const userID = "moving-break-user"
	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	breakStartedAt := now.Add(-5 * time.Minute)

	rooms := []struct {
		name         string
		fromMember   bool
		toMember     bool
		targetSeatID int
	}{
		{"通常席から通常席", false, false, 2},
		{"通常席からメンバー席", false, true, 1},
		{"メンバー席から通常席", true, false, 1},
		{"メンバー席からメンバー席", true, true, 2},
	}
	tests := []struct {
		name           string
		state          repository.SeatState
		remaining      time.Duration // 移動前の自動退室予定までの残り時間
		breakRemaining time.Duration // 移動前の休憩終了予定までの残り時間
		durationMin    int           // 0 なら時間指定なし
		wantUntil      time.Duration
		wantStateUntil time.Duration
	}{
		{"休憩中・時間指定なし・分の切り捨てで自動退室予定が早まる", repository.BreakState, 20*time.Minute + 59*time.Second, 20*time.Minute + 59*time.Second, 0, 20 * time.Minute, 20 * time.Minute},
		{"休憩中・時間指定なし・休憩終了予定が切り捨て後の自動退室予定の1秒前", repository.BreakState, 20*time.Minute + 59*time.Second, 20*time.Minute - time.Second, 0, 20 * time.Minute, 20*time.Minute - time.Second},
		{"休憩中・時間指定なし・残り1分未満", repository.BreakState, 30 * time.Second, 30 * time.Second, 0, 0, 0},
		{"休憩中・時間指定なし・休憩が先に終わる", repository.BreakState, 60 * time.Minute, 10 * time.Minute, 0, 60 * time.Minute, 10 * time.Minute},
		{"休憩中・時間指定あり・休憩終了予定より短い", repository.BreakState, 60 * time.Minute, 30 * time.Minute, 15, 15 * time.Minute, 15 * time.Minute},
		{"休憩中・時間指定あり・休憩終了予定と同じ", repository.BreakState, 60 * time.Minute, 30 * time.Minute, 30, 30 * time.Minute, 30 * time.Minute},
		{"休憩中・時間指定あり・休憩終了予定より長い", repository.BreakState, 60 * time.Minute, 30 * time.Minute, 90, 90 * time.Minute, 30 * time.Minute},
		{"作業中・時間指定なし", repository.WorkState, 20*time.Minute + 59*time.Second, 20*time.Minute + 59*time.Second, 0, 20 * time.Minute, 20 * time.Minute},
		{"作業中・時間指定あり", repository.WorkState, 60 * time.Minute, 60 * time.Minute, 15, 15 * time.Minute, 15 * time.Minute},
	}

	for _, room := range rooms {
		for _, tt := range tests {
			t.Run(room.name+"/"+tt.name, func(t *testing.T) {
				currentSeat := repository.SeatDoc{
					SeatID: 1, UserID: userID, SessionID: "moving-session", WorkName: "読書", State: tt.state,
					EnteredAt: now.Add(-30 * time.Minute), Until: now.Add(tt.remaining),
					CurrentStateStartedAt: breakStartedAt, CurrentStateUntil: now.Add(tt.breakRemaining), CurrentSegmentStartedAt: breakStartedAt,
				}
				constants := repository.ConstantsConfigDoc{MaxSeats: 3, MemberMaxSeats: 3, MaxWorkTimeMin: 300, RecentRangeMin: 180, RecentThresholdMin: 600, YoutubeMembershipEnabled: true}

				ctrl := gomock.NewController(t)
				mockDB := mock_repository.NewMockRepository(ctrl)
				mockDB.EXPECT().FirestoreClient().Return(retryingDBClient(ctrl, 1, nil)).AnyTimes()
				mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), gomock.Any()).Return(constants, nil).AnyTimes()
				mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Not(gomock.Nil()), userID, room.fromMember).Return(currentSeat, nil).AnyTimes()
				mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Not(gomock.Nil()), userID, !room.fromMember).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
				mockDB.EXPECT().ReadSeat(gomock.Any(), gomock.Any(), room.targetSeatID, room.toMember).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
				mockDB.EXPECT().ReadSeatLimitsWHITEListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), userID, gomock.Any()).Return([]repository.SeatLimitDoc{{Until: now.Add(time.Hour)}}, nil).AnyTimes()
				mockDB.EXPECT().ReadSeatLimitsBLACKListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), userID, gomock.Any()).Return(nil, nil).AnyTimes()
				mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), userID).Return(repository.UserDoc{IsContinuousActive: true, CurrentActivityStateStarted: now.Add(-time.Hour)}, nil).AnyTimes()
				mockDB.EXPECT().ReadWorkStateSegmentsBySessionID(gomock.Any(), currentSeat.SessionID).Return(nil, nil).AnyTimes()
				mockDB.EXPECT().DeleteSeat(gomock.Any(), gomock.Any(), currentSeat.SeatID, room.fromMember).Return(nil).Times(1)
				mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
				mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
				mockDB.EXPECT().UpdateUserLastExitedDate(gomock.Any(), userID, gomock.Any()).Return(nil).Times(1)
				mockDB.EXPECT().UpdateUserLastEnteredDate(gomock.Any(), userID, gomock.Any()).Return(nil).Times(1)
				mockDB.EXPECT().UpdateUserTotalTime(gomock.Any(), userID, gomock.Any(), gomock.Any()).Return(nil).Times(1)
				mockDB.EXPECT().UpdateUserRankPoint(gomock.Any(), userID, gomock.Any()).Return(nil).Times(1)
				var moved repository.SeatDoc
				mockDB.EXPECT().CreateSeat(gomock.Any(), gomock.Any(), room.toMember).DoAndReturn(func(_ *firestore.Transaction, seat repository.SeatDoc, _ bool) error {
					moved = seat
					return nil
				}).Times(1)
				bot := mock_youtubebot.NewMockLiveChatBot(ctrl)
				bot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).Return(nil).Times(1)

				app := &WorkspaceApp{
					Configs: &Configs{Constants: constants}, Repository: mockDB, LiveChatBot: bot, alertOwnerBot: moderatorbot.DummyMessageBot{},
					ProcessedUserID: userID, ProcessedUserDisplayName: "移動ユーザー", ProcessedUserIsMember: true,
					nowFunc: func() time.Time { return now },
				}
				require.NoError(t, app.In(context.Background(), &utils.InOption{
					IsSeatIDSet: true, SeatID: room.targetSeatID, IsMemberSeat: room.toMember,
					MinWorkOrderOption: &utils.MinWorkOrderOption{IsDurationMinSet: tt.durationMin > 0, DurationMin: tt.durationMin},
				}))

				assert.Equal(t, tt.state, moved.State)
				assert.Equal(t, tt.wantUntil, moved.Until.Sub(now), "自動退室予定")
				assert.Equal(t, tt.wantStateUntil, moved.CurrentStateUntil.Sub(now), "現在の状態の終了予定")
				assert.False(t, moved.CurrentStateUntil.After(moved.Until), "休憩の終了予定が自動退室予定を超えている")
				if tt.state == repository.BreakState {
					assert.True(t, moved.CurrentStateStartedAt.Equal(breakStartedAt), "休憩の開始時刻は引き継ぐ")
				}
			})
		}
	}
}
