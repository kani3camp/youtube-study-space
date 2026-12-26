package workspaceapp

import (
	"context"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"go.uber.org/mock/gomock"

	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
)

// 入室したとき、連続中の状態が残っていても、最後の活動が一昨日以前なら開始日を入室時刻に置き直す。
// 昨日までなら、今日はまだ来ていないだけで連続は切れていないので、開始日をそのままにする。
func TestEnterRoom_ResetsStaleContinuousActiveStart(t *testing.T) {
	jst := timeutil.JapanLocation()
	enterAt := time.Date(2026, time.December, 13, 0, 5, 0, 0, jst)

	tests := []struct {
		name               string
		isContinuousActive bool
		lastActiveAt       time.Time
		wantUpdate         bool
	}{
		{"連続中で、最後が昨日の終わりなら、開始日を残す", true, time.Date(2026, time.December, 12, 23, 59, 0, 0, jst), false},
		{"連続中で、最後が昨日の0時ちょうどなら、開始日を残す", true, time.Date(2026, time.December, 12, 0, 0, 0, 0, jst), false},
		{"連続中でも、最後が一昨日の終わりなら、開始日を置き直す", true, time.Date(2026, time.December, 11, 23, 59, 0, 0, jst), true},
		{"連続中でも、最後がずっと前なら、開始日を置き直す", true, time.Date(2026, time.December, 9, 12, 0, 0, 0, jst), true},
		{"連続中でなければ、開始日を置く", false, time.Date(2026, time.December, 12, 12, 0, 0, 0, jst), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockDB := mock_repository.NewMockRepository(ctrl)
			mockDB.EXPECT().CreateSeat(gomock.Any(), gomock.Any(), false).Return(nil)
			mockDB.EXPECT().UpdateUserLastEnteredDate(gomock.Any(), "test_user_id", enterAt).Return(nil)
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			if tt.wantUpdate {
				mockDB.EXPECT().UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(
					gomock.Any(), gomock.Any(), "test_user_id", true, enterAt).Return(nil).Times(1)
			}
			// 開始日を残すときは、連続の状態を書く呼び出しがモックにないので、呼ばれればテストが失敗する。

			app := WorkspaceApp{Repository: mockDB}
			_, err := app.enterRoom(
				context.Background(), &firestore.Transaction{},
				"test_user_id", "テストユーザー", "", 1, false, "", 60,
				repository.SeatAppearance{}, "", repository.WorkState,
				tt.isContinuousActive, tt.lastActiveAt, time.Time{}, time.Time{}, enterAt, "synthetic-session",
			)
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
