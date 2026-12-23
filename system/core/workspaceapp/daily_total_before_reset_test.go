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

	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
)

// 日次処理が前の日の分を0に戻す前でも、当日の作業時間に前の日の分を混ぜない。
func TestDailyTotalBeforeDailyReset(t *testing.T) {
	midnight := time.Date(2026, 2, 2, 0, 0, 0, 0, timeutil.JapanLocation())
	const (
		userID   = "synthetic-user"
		totalSec = 100 * 60 * 60
	)

	for _, tt := range []struct {
		name           string
		lastExited     time.Time
		storedDailySec int
		wantDailySec   int // 90秒の作業を足した、当日の作業時間
	}{
		{"最後の退室が前の日の終わり", midnight.Add(-time.Microsecond), 8 * 60 * 60, 90},
		{"最後の退室が当日", midnight.Add(time.Minute), 45, 45 + 90},
		{"0時からずっと作業して退室", midnight.Add(time.Minute), 60, 60 + 90},
		// 前の日の1時間に、当日の30秒を足して保存された値。
		{"前の日の分を引かない版が当日に退室させた", midnight.Add(30 * time.Second), 60*60 + 30, 30 + 90},
		{"前の日の分を引かない版が0時ちょうどに退室させた", midnight, 60 * 60, 90},
	} {
		enteredAt := midnight.Add(2 * time.Minute)
		now := enteredAt.Add(90 * time.Second)
		user := repository.UserDoc{TotalStudySec: totalSec, DailyTotalStudySec: tt.storedDailySec, LastExited: tt.lastExited}
		seat := repository.SeatDoc{
			SeatID: 1, UserID: userID, State: repository.WorkState,
			EnteredAt: enteredAt, CurrentStateStartedAt: enteredAt, CurrentSegmentStartedAt: enteredAt,
		}

		t.Run(tt.name+"/退室", func(t *testing.T) {
			mockDB := mock_repository.NewMockRepository(gomock.NewController(t))
			mockDB.EXPECT().DeleteSeat(gomock.Any(), gomock.Any(), 1, false).Return(nil)
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			mockDB.EXPECT().UpdateUserLastExitedDate(gomock.Any(), userID, now).Return(nil)
			mockDB.EXPECT().UpdateUserTotalTime(gomock.Any(), userID, totalSec+90, tt.wantDailySec).Return(nil)
			app := WorkspaceApp{Repository: mockDB}

			_, err := app.exitRoomAt(context.Background(), &firestore.Transaction{}, false, seat, &user, nil, now)

			require.NoError(t, err)
		})

		t.Run(tt.name+"/入室中の表示", func(t *testing.T) {
			mockDB := mock_repository.NewMockRepository(gomock.NewController(t))
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), userID, true).Return(repository.SeatDoc{}, status.Error(codes.NotFound, ""))
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), userID, false).Return(seat, nil).Times(2)
			mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), userID).Return(user, nil)
			app := WorkspaceApp{Repository: mockDB, nowFunc: func() time.Time { return now }}

			total, daily, err := app.GetUserRealtimeTotalStudyDurations(context.Background(), &firestore.Transaction{}, userID)

			require.NoError(t, err)
			assert.Equal(t, (totalSec+90)*time.Second, total)
			assert.Equal(t, time.Duration(tt.wantDailySec)*time.Second, daily)
		})
	}
}
