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

// 対象者の抽出から減点までを通した日次処理の回帰テスト。
// 減点は最終退室から、抽出は最終入室と最終退室の和集合で行うため、延長で何日座った人でも、
// 日次処理が1日抜けた場合でも、30日目の減点が抜けず、両方の条件に当てはまる人が二重に減点されることもない。
func TestDailyRPBatchPenalizesOncePerTierThroughTargetSelection(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	repo := integrationtest.NewFirestoreController(t)
	ctx := context.Background()

	exitedAt := time.Date(2026, 10, 1, 15, 0, 0, 0, timeutil.JapanLocation())
	newUser := func(id string, entered, exited time.Time) {
		require.NoError(t, repo.CreateUser(ctx, nil, id, repository.UserDoc{
			RankPoint: 1000, IsContinuousActive: true, CurrentActivityStateStarted: entered,
			LastEntered: entered, LastExited: exited,
		}))
	}
	const (
		shortStay = "UCsyntheticRPTarget00001" // 最終入室と最終退室が近い（両方の条件に当てはまる）
		longStay  = "UCsyntheticRPTarget00002" // 延長を繰り返して5日座った（最終入室だけが期間外になりうる）
		stale     = "UCsyntheticRPTarget00003" // 最終入室も最終退室も十分に古い
	)
	newUser(shortStay, exitedAt.Add(-5*time.Hour), exitedAt)
	newUser(longStay, exitedAt.AddDate(0, 0, -5), exitedAt)
	staleExit := exitedAt.AddDate(0, 0, -60)
	require.NoError(t, repo.CreateUser(ctx, nil, stale, repository.UserDoc{
		RankPoint: 500, LastEntered: staleExit.Add(-time.Hour), LastExited: staleExit,
	}))

	now := exitedAt
	app := &WorkspaceApp{Configs: &Configs{}, Repository: repo, nowFunc: func() time.Time { return now }}
	runBatch := func(daysAfterExit int) {
		now = exitedAt.AddDate(0, 0, daysAfterExit)
		ids, err := app.GetUserIDsToProcessRP(ctx)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{shortStay, longStay}, ids, "daysAfterExit=%d: 重複なく、期間外の人は含まない", daysAfterExit)
		for _, id := range ids {
			require.NoError(t, app.UpdateUserRP(ctx, id, now))
		}
	}
	rankPoint := func(id string) int {
		doc, err := repo.ReadUser(ctx, nil, id)
		require.NoError(t, err)
		return doc.RankPoint
	}

	for day := 0; day <= 29; day++ {
		runBatch(day)
	}
	for _, id := range []string{shortStay, longStay} {
		assert.Equal(t, 400, rankPoint(id), "29日目まで段ごとに一度ずつ減る（1000 × 0.8 × 0.5）: %s", id)
	}

	runBatch(30)
	for _, id := range []string{shortStay, longStay} {
		assert.Equal(t, 0, rankPoint(id), "退室30日目に0になる: %s", id)
	}
	assert.Equal(t, 500, rankPoint(stale))

	// 31日目に同じ日次処理を流しても変わらない。
	runBatch(31)
	assert.Equal(t, 0, rankPoint(shortStay))
	assert.Equal(t, 0, rankPoint(longStay))
}

// 日次処理が30日目に動かず、31日目に動いても、30日の段の減点が抜けない。
func TestDailyRPBatchReachesFinalPenaltyWhenBatchSkippedADay(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	repo := integrationtest.NewFirestoreController(t)
	ctx := context.Background()

	exitedAt := time.Date(2026, 10, 1, 15, 0, 0, 0, timeutil.JapanLocation())
	const userID = "UCsyntheticRPTarget00004"
	enteredAt := exitedAt.AddDate(0, 0, -5)
	require.NoError(t, repo.CreateUser(ctx, nil, userID, repository.UserDoc{
		RankPoint: 1000, IsContinuousActive: true, CurrentActivityStateStarted: enteredAt,
		LastEntered: enteredAt, LastExited: exitedAt,
	}))

	now := exitedAt
	app := &WorkspaceApp{Configs: &Configs{}, Repository: repo, nowFunc: func() time.Time { return now }}
	runBatch := func(daysAfterExit int) {
		now = exitedAt.AddDate(0, 0, daysAfterExit)
		ids, err := app.GetUserIDsToProcessRP(ctx)
		require.NoError(t, err)
		for _, id := range ids {
			require.NoError(t, app.UpdateUserRP(ctx, id, now))
		}
	}
	for day := 0; day <= 29; day++ {
		runBatch(day)
	}
	runBatch(32) // 30・31日目の処理が抜けて、32日目に動く
	doc, err := repo.ReadUser(ctx, nil, userID)
	require.NoError(t, err)
	assert.Equal(t, 0, doc.RankPoint)
}
