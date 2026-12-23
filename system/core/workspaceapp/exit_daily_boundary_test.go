package workspaceapp

import (
	"context"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	mock_moderatorbot "app.modules/core/moderatorbot/mocks"
	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
)

// 0時の直前1秒以内に始まった作業・休憩でも、退室時に前日の累計を当日分へ加えない。
func TestExitRoomAtDailyWorkAtMidnightBoundary(t *testing.T) {
	midnight := time.Date(2026, 2, 2, 0, 0, 0, 0, timeutil.JapanLocation())
	exitDate := midnight.Add(time.Hour + 200*time.Millisecond)
	const previousWorkSec = 3600

	for _, tt := range []struct {
		name         string
		state        repository.SeatState
		startedAt    time.Time
		dailyWorkSec int
		wantTotalSec int
		wantDailySec int
	}{
		{name: "0時の直前に始めた作業中に退室", state: repository.WorkState, startedAt: midnight.Add(-100 * time.Millisecond), dailyWorkSec: previousWorkSec, wantTotalSec: 7200, wantDailySec: 3600},
		{name: "0時の直前に始めた休憩中に退室", state: repository.BreakState, startedAt: midnight.Add(-100 * time.Millisecond), dailyWorkSec: previousWorkSec, wantTotalSec: 3600, wantDailySec: 0},
		{name: "0時ちょうどに始めた作業中に退室", state: repository.WorkState, startedAt: midnight, dailyWorkSec: 0, wantTotalSec: 7200, wantDailySec: 3600},
		{name: "0時ちょうどに始めた休憩中に退室", state: repository.BreakState, startedAt: midnight, dailyWorkSec: 0, wantTotalSec: 3600, wantDailySec: 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockDB := mock_repository.NewMockRepository(ctrl)
			mockDB.EXPECT().DeleteSeat(gomock.Any(), gomock.Any(), 1, false).Return(nil)
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			mockDB.EXPECT().UpdateUserLastExitedDate(gomock.Any(), "synthetic-user", exitDate).Return(nil)
			mockDB.EXPECT().UpdateUserTotalTime(gomock.Any(), "synthetic-user", tt.wantTotalSec, tt.wantDailySec).Return(nil)

			// 期待値を置かないので、検算の通知が出ると失敗する。
			ownerBot := mock_moderatorbot.NewMockMessageBot(ctrl)
			app := WorkspaceApp{Repository: mockDB, alertOwnerBot: ownerBot}
			seat := repository.SeatDoc{
				SeatID: 1, UserID: "synthetic-user", State: tt.state,
				CurrentStateStartedAt: tt.startedAt, CurrentSegmentStartedAt: tt.startedAt,
				CumulativeWorkSec: previousWorkSec, DailyCumulativeWorkSec: tt.dailyWorkSec,
			}
			segments := []repository.WorkSegmentDoc{{
				SegmentType: repository.WorkState,
				StartedAt:   tt.startedAt.Add(-previousWorkSec * time.Second),
				EndedAt:     tt.startedAt,
				DurationSec: previousWorkSec,
			}}

			workedSec, err := app.exitRoomAt(context.Background(), &firestore.Transaction{}, false, seat, &repository.UserDoc{}, segments, exitDate)

			require.NoError(t, err)
			assert.Equal(t, tt.wantTotalSec, workedSec)
		})
	}
}
