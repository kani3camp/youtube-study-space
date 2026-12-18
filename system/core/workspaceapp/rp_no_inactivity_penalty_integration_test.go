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

// 日次処理（対象者の抽出から更新まで）を毎日流しても、休んだ人のRPは減らない。
// 連続状態は従来どおり「休み中・開始＝最後に活動した時刻」になり、過去の減点の記録は書き換えない。
// 処理の対象になった日は last-rp-processed がその日の時刻に進み、対象期間（最終入室から31日）を過ぎた日は進まない。
// 対象から漏れた日があっても、RPが変わらないだけのテストにならないように、処理日時でも確かめる。
func TestDailyBatchDoesNotPenalizeRankPointWhileResting(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	repo := integrationtest.NewFirestoreController(t)
	ctx := context.Background()

	exitedAt := time.Date(2026, 10, 1, 15, 0, 0, 0, timeutil.JapanLocation())
	const userID = "UCsyntheticNoPenalty00001"
	require.NoError(t, repo.CreateUser(ctx, nil, userID, repository.UserDoc{
		RankPoint: 1000, LastPenaltyImposedDays: 3, IsContinuousActive: true,
		CurrentActivityStateStarted: exitedAt.AddDate(0, 0, -5),
		LastEntered:                 exitedAt.Add(-time.Hour), LastExited: exitedAt,
	}))

	// 最終入室は退室の1時間前なので、対象期間は退室から30日目まで（31日目は最終入室が31日より前になる）。
	const lastProcessedRestDay = 30

	now := exitedAt
	app := &WorkspaceApp{Configs: &Configs{}, Repository: repo, nowFunc: func() time.Time { return now }}
	for restDays := 0; restDays <= 35; restDays++ {
		now = exitedAt.AddDate(0, 0, restDays)
		ids, err := app.GetUserIDsToProcessRP(ctx)
		require.NoError(t, err)
		for _, id := range ids {
			require.NoError(t, app.UpdateUserRP(ctx, id, now))
		}
		doc, err := repo.ReadUser(ctx, nil, userID)
		require.NoError(t, err)
		assert.Equal(t, 1000, doc.RankPoint, "restDays=%d", restDays)
		assert.Equal(t, 3, doc.LastPenaltyImposedDays, "restDays=%d", restDays)
		wantProcessed := now
		if restDays > lastProcessedRestDay {
			wantProcessed = exitedAt.AddDate(0, 0, lastProcessedRestDay)
		}
		assert.True(t, doc.LastRPProcessed.Equal(wantProcessed), "restDays=%d: last-rp-processed=%v, want %v", restDays, doc.LastRPProcessed, wantProcessed)
	}
	doc, err := repo.ReadUser(ctx, nil, userID)
	require.NoError(t, err)
	assert.False(t, doc.IsContinuousActive)
	assert.True(t, doc.CurrentActivityStateStarted.Equal(exitedAt))
}
