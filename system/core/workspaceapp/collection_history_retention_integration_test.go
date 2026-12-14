//go:build integration

package workspaceapp

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/internal/integrationtest"
)

// Bot は生ライブチャットを書き込まないが、古い writer が再び書いた場合に備えて、
// 日次バッチは保持期間を過ぎた live-chat-history を Firestore から削除し続ける。
// 1 回のトランザクションの上限（500 件）を超える期限切れ行も削除し、期限内の行は残すことを固定する。
func TestDailyBatchPurgesExpiredRawLiveChatAndKeepsRecentRows(t *testing.T) {
	integrationtest.ResetFirestore(t)
	repo := integrationtest.NewFirestoreController(t)
	ctx := context.Background()
	client := repo.FirestoreClient()

	const retentionDays = 5
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, timeutil.JapanLocation())
	cutoff := collectionHistoryRetentionCutoff(now, retentionDays)
	require.Equal(t, time.Date(2026, 12, 9, 0, 0, 0, 0, timeutil.JapanLocation()), cutoff)

	const expiredRawRows = repository.FirestoreWritesLimitPerRequest + 1
	create := func(collection, id, field string, at time.Time) {
		t.Helper()
		_, err := client.Collection(collection).Doc(id).Create(ctx, map[string]any{field: at})
		require.NoError(t, err)
	}
	for i := range expiredRawRows {
		create(repository.LiveChatHistory, fmt.Sprintf("expired-%04d", i), repository.PublishedAtDocProperty, cutoff.Add(-time.Duration(i+1)*time.Minute))
	}
	retained := map[string]time.Time{
		"at-cutoff": cutoff,
		"recent":    now.Add(-time.Hour),
	}
	for id, publishedAt := range retained {
		create(repository.LiveChatHistory, id, repository.PublishedAtDocProperty, publishedAt)
	}
	create(repository.UserActivities, "expired-activity", repository.TakenAtDocProperty, cutoff.Add(-time.Minute))
	create(repository.OrderHistory, "expired-order", repository.OrderedAtDocProperty, cutoff.Add(-time.Minute))

	app := &WorkspaceApp{Repository: repo}
	liveChat, activities, orders, err := app.DeleteCollectionHistoryBeforeDate(ctx, cutoff)
	require.NoError(t, err)
	require.Equal(t, expiredRawRows, liveChat)
	require.Equal(t, 1, activities)
	require.Equal(t, 1, orders)

	rows, err := client.Collection(repository.LiveChatHistory).Documents(ctx).GetAll()
	require.NoError(t, err)
	remaining := make([]string, 0, len(rows))
	for _, row := range rows {
		remaining = append(remaining, row.Ref.ID)
	}
	require.ElementsMatch(t, []string{"at-cutoff", "recent"}, remaining)

	// 2 回目の実行は削除対象がなく、期限内の行もそのまま残る。
	liveChat, _, _, err = app.DeleteCollectionHistoryBeforeDate(ctx, cutoff)
	require.NoError(t, err)
	require.Zero(t, liveChat)
	rows, err = client.Collection(repository.LiveChatHistory).Documents(ctx).GetAll()
	require.NoError(t, err)
	require.Len(t, rows, len(retained))
}
