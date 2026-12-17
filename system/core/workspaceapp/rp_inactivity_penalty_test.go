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

// newStatefulRPApp は UpdateUserRP が読み書きするユーザー文書を doc に保持するアプリを返す。
func newStatefulRPApp(t *testing.T, doc *repository.UserDoc) *WorkspaceApp {
	t.Helper()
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
	mockDB.EXPECT().UpdateUserLastPenaltyImposedDays(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ *firestore.Transaction, _ string, days int) error {
			doc.LastPenaltyImposedDays = days
			return nil
		},
	).AnyTimes()
	mockDB.EXPECT().UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ *firestore.Transaction, _ string, active bool, started time.Time) error {
			doc.IsContinuousActive = active
			doc.CurrentActivityStateStarted = started
			return nil
		},
	).AnyTimes()
	mockDB.EXPECT().UpdateUserRankPoint(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ *firestore.Transaction, _ string, rp int) error {
			doc.RankPoint = rp
			return nil
		},
	).AnyTimes()
	mockDB.EXPECT().UpdateUserLastRPProcessed(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ *firestore.Transaction, _ string, processed time.Time) error {
			doc.LastRPProcessed = processed
			return nil
		},
	).AnyTimes()
	return &WorkspaceApp{Repository: mockDB}
}

// 日次処理を毎日流しても、休みの間のRPは段ごとに一度だけ減る。
// 同じ日の2回目の実行と、反映前に保存された段の間の値（4）からの再開でも二重にならない。
func TestUpdateUserRP_InactivityPenaltyOncePerTier(t *testing.T) {
	now := timeutil.JstNow()

	t.Run("0日目から35日目まで毎日動かす", func(t *testing.T) {
		lastExited := now.AddDate(0, 0, -40)
		doc := &repository.UserDoc{
			RankPoint: 1000, LastEntered: lastExited.Add(-time.Hour), LastExited: lastExited,
			IsContinuousActive: true, CurrentActivityStateStarted: lastExited.AddDate(0, 0, -5),
			LastRPProcessed: now.AddDate(0, 0, -50),
		}
		app := newStatefulRPApp(t, doc)

		var got []int
		for inactiveDays := 0; inactiveDays <= 35; inactiveDays++ {
			doc.LastExited = now.AddDate(0, 0, -inactiveDays)
			doc.LastEntered = doc.LastExited.Add(-time.Hour)
			doc.LastRPProcessed = now.AddDate(0, 0, -1) // 前日までに処理済み
			assert.NoError(t, app.UpdateUserRP(context.Background(), "user", now))
			got = append(got, doc.RankPoint)

			// 同じ日の2回目は何も変えない。
			after := *doc
			assert.NoError(t, app.UpdateUserRP(context.Background(), "user", now))
			assert.Equal(t, after, *doc, "inactiveDays=%d", inactiveDays)
		}

		want := make([]int, 0, 36)
		for inactiveDays := 0; inactiveDays <= 35; inactiveDays++ {
			switch {
			case inactiveDays >= 30:
				want = append(want, 0)
			case inactiveDays >= 7:
				want = append(want, 400)
			case inactiveDays >= 3:
				want = append(want, 800)
			default:
				want = append(want, 1000)
			}
		}
		assert.Equal(t, want, got)
	})

	t.Run("段の間の古い保存値から再開しても減らない", func(t *testing.T) {
		lastExited := now.AddDate(0, 0, -5)
		doc := &repository.UserDoc{
			RankPoint: 800, LastPenaltyImposedDays: 4, LastEntered: lastExited.Add(-time.Hour), LastExited: lastExited,
			IsContinuousActive: false, CurrentActivityStateStarted: lastExited,
			LastRPProcessed: now.AddDate(0, 0, -1),
		}
		app := newStatefulRPApp(t, doc)
		assert.NoError(t, app.UpdateUserRP(context.Background(), "user", now))
		assert.Equal(t, 800, doc.RankPoint)
		assert.Equal(t, 4, doc.LastPenaltyImposedDays)
	})
}

// 対象者を選ぶ期間は、30日の段に達する日まで、最長の入室時間と日次処理の抜けの余裕を含めて対象に残す長さにする。
func TestRPTargetLookbackCoversFinalPenaltyWithLongestStay(t *testing.T) {
	const day = 24 * time.Hour
	tests := []struct {
		name           string
		maxWorkTimeMin int
		want           time.Duration
	}{
		{name: "設定が未設定でも入室時間は24時間以上を見込む", maxWorkTimeMin: 0, want: 30*day + 24*time.Hour + 3*day},
		{name: "最大入室時間が24時間より短い設定でも24時間を見込む", maxWorkTimeMin: 300, want: 30*day + 24*time.Hour + 3*day},
		{name: "最大入室時間が24時間より長い設定ならその長さを見込む", maxWorkTimeMin: 36 * 60, want: 30*day + 36*time.Hour + 3*day},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := &WorkspaceApp{Configs: &Configs{Constants: repository.ConstantsConfigDoc{MaxWorkTimeMin: tt.maxWorkTimeMin}}}
			assert.Equal(t, tt.want, app.rpTargetLookback())
		})
	}
}
