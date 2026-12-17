//go:build integration

package workspaceapp

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/internal/integrationtest"
)

// 対象者の抽出（最終入室から数える）から減点（最終退室から数える）までを通して、
// 最長の入室時間の人や、日次処理が1日抜けた場合でも、30日目の減点が抜けずRPが0になる。
func TestDailyRPBatchReachesFinalPenaltyForLongStayAndSkippedDay(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	repo := integrationtest.NewFirestoreController(t)
	ctx := context.Background()

	constants := repository.ConstantsConfigDoc{MaxWorkTimeMin: 300}
	exitedAt := time.Date(2026, 10, 1, 15, 0, 0, 0, timeutil.JapanLocation())
	enteredAt := exitedAt.Add(-time.Duration(constants.MaxWorkTimeMin) * time.Minute)
	const userID = "UCsyntheticRPTarget00001"
	require.NoError(t, repo.CreateUser(ctx, nil, userID, repository.UserDoc{
		RankPoint: 1000, IsContinuousActive: true, CurrentActivityStateStarted: enteredAt,
		LastEntered: enteredAt, LastExited: exitedAt,
	}))
	// 期間外（最終入室が十分に古い）のユーザーは対象に含まれない。
	const staleUserID = "UCsyntheticRPTarget00002"
	staleEntered := exitedAt.AddDate(0, 0, -60)
	require.NoError(t, repo.CreateUser(ctx, nil, staleUserID, repository.UserDoc{
		RankPoint: 500, LastEntered: staleEntered, LastExited: staleEntered.Add(time.Hour),
	}))

	now := exitedAt
	app := &WorkspaceApp{Configs: &Configs{Constants: constants}, Repository: repo, nowFunc: func() time.Time { return now }}
	runBatch := func(daysAfterExit int) {
		now = exitedAt.AddDate(0, 0, daysAfterExit)
		ids, err := app.GetUserIDsToProcessRP(ctx)
		require.NoError(t, err)
		assert.NotContains(t, ids, staleUserID, "daysAfterExit=%d", daysAfterExit)
		for _, id := range ids {
			require.NoError(t, app.UpdateUserRP(ctx, id, now))
		}
	}
	rankPoint := func() int {
		doc, err := repo.ReadUser(ctx, nil, userID)
		require.NoError(t, err)
		return doc.RankPoint
	}

	for day := 0; day <= 29; day++ {
		runBatch(day)
	}
	assert.Equal(t, 400, rankPoint(), "29日目まで段ごとに一度ずつ減る（1000 × 0.8 × 0.5）")

	// 30日目の日次処理が動かず、31日目に動く。
	runBatch(31)
	assert.Equal(t, 0, rankPoint(), "30日の段に達した人が対象から外れずRPが0になる")

	// 以降も対象に残っても減点は二重にならない。
	runBatch(32)
	assert.Equal(t, 0, rankPoint())
}
