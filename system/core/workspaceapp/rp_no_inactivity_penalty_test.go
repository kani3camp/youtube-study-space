package workspaceapp

import (
	"context"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
)

// 日次のRP更新は、休んだ日数が何日でも利用者のRPを変えない。RPを書く処理（UpdateUserRankPoint）や
// 減点の記録を書く処理は、モックに登録していないので、呼ばれればテストが失敗する。
// 連続状態（連続中か、その状態の開始時刻）は従来どおり更新され、同じ日の2回目の実行は何も書かない。
func TestUpdateUserRP_DoesNotChangeRankPointWhileResting(t *testing.T) {
	const legacyRankPoint = 1000
	lastExited := time.Date(2026, time.October, 1, 15, 0, 0, 0, timeutil.JapanLocation())
	doc := &repository.UserDoc{
		RankPoint: legacyRankPoint, LastPenaltyImposedDays: 3,
		LastEntered: lastExited.Add(-time.Hour), LastExited: lastExited,
		IsContinuousActive: true, CurrentActivityStateStarted: lastExited.AddDate(0, 0, -5),
		LastRPProcessed: lastExited.AddDate(0, 0, -1),
	}

	ctrl := gomock.NewController(t)
	mockDB := mock_repository.NewMockRepository(ctrl)
	mockClient := mock_repository.NewMockDBClient(ctrl)
	mockDB.EXPECT().FirestoreClient().Return(mockClient).AnyTimes()
	mockClient.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
			return f(ctx, &firestore.Transaction{})
		},
	).AnyTimes()
	mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, *firestore.Transaction, string) (repository.UserDoc, error) { return *doc, nil },
	).AnyTimes()
	mockDB.EXPECT().UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ *firestore.Transaction, _ string, active bool, started time.Time) error {
			doc.IsContinuousActive = active
			doc.CurrentActivityStateStarted = started
			return nil
		},
	).AnyTimes()
	mockDB.EXPECT().UpdateUserLastRPProcessed(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ *firestore.Transaction, _ string, processed time.Time) error {
			doc.LastRPProcessed = processed
			return nil
		},
	).AnyTimes()
	app := &WorkspaceApp{Repository: mockDB}

	for restDays := 0; restDays <= 35; restDays++ {
		now := lastExited.AddDate(0, 0, restDays)
		assert.NoError(t, app.UpdateUserRP(context.Background(), "user", now), "restDays=%d", restDays)
		assert.Equal(t, legacyRankPoint, doc.RankPoint, "restDays=%d", restDays)
		assert.Equal(t, 3, doc.LastPenaltyImposedDays, "restDays=%d: 既存の保存値は書き換えない", restDays)

		// 同じ日の2回目は何も変えない。
		after := *doc
		assert.NoError(t, app.UpdateUserRP(context.Background(), "user", now))
		assert.Equal(t, after, *doc, "restDays=%d", restDays)
	}
	assert.False(t, doc.IsContinuousActive)
	assert.True(t, doc.CurrentActivityStateStarted.Equal(lastExited))
}
