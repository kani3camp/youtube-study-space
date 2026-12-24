//go:build integration

package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"

	"app.modules/core/moderatorbot"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/internal/integrationtest"
)

var errSyntheticTransfer = errors.New("synthetic BigQuery transfer failure")

// Bot は生ライブチャットを書き込まないが、古い writer が再び書いた場合に備えて、
// 日次バッチは保持期間を過ぎた live-chat-history を Firestore から削除し続ける。
// 日次バッチの入口 BackupCollectionHistoryFromGcsToBigquery を通し（BigQuery 転送だけを差し替える）、
// 転送が失敗した日は何も削除しないこと、転送が成功した日は 1 回のトランザクションの上限（500 件）を超える
// 期限切れ行も削除して期限内の行は残すこと、同じ日の再実行では転送も削除も行わないことを固定する。
func TestDailyBatchPurgesExpiredRawLiveChatAndKeepsRecentRows(t *testing.T) {
	integrationtest.ResetFirestore(t)
	repo := integrationtest.NewFirestoreController(t)
	ctx := context.Background()
	client := repo.FirestoreClient()

	const retentionDays = 5
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, timeutil.JapanLocation())
	previousTransfer := now.AddDate(0, 0, -1)
	cutoff := collectionHistoryRetentionCutoff(now, retentionDays)
	require.Equal(t, time.Date(2026, 12, 9, 0, 0, 0, 0, timeutil.JapanLocation()), cutoff)

	constants := repository.ConstantsConfigDoc{CollectionHistoryRetentionDays: retentionDays, LastTransferCollectionHistoryBigquery: previousTransfer}
	_, err := client.Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(ctx, constants)
	require.NoError(t, err)

	const expiredRawRows = repository.FirestoreWritesLimitPerRequest + 1
	create := func(collection, id, field string, at time.Time) {
		t.Helper()
		_, err := client.Collection(collection).Doc(id).Create(ctx, map[string]any{field: at})
		require.NoError(t, err)
	}
	for i := range expiredRawRows {
		create(repository.LiveChatHistory, fmt.Sprintf("expired-%04d", i), repository.PublishedAtDocProperty, cutoff.Add(-time.Duration(i+1)*time.Minute))
	}
	retained := []string{"at-cutoff", "recent"}
	create(repository.LiveChatHistory, "at-cutoff", repository.PublishedAtDocProperty, cutoff)
	create(repository.LiveChatHistory, "recent", repository.PublishedAtDocProperty, now.Add(-time.Hour))
	create(repository.UserActivities, "expired-activity", repository.TakenAtDocProperty, cutoff.Add(-time.Minute))
	create(repository.UserActivities, "at-cutoff", repository.TakenAtDocProperty, cutoff)
	create(repository.UserActivities, "recent", repository.TakenAtDocProperty, now.Add(-time.Hour))
	create(repository.OrderHistory, "expired-order", repository.OrderedAtDocProperty, cutoff.Add(-time.Minute))
	create(repository.OrderHistory, "at-cutoff", repository.OrderedAtDocProperty, cutoff)
	create(repository.OrderHistory, "recent", repository.OrderedAtDocProperty, now.Add(-time.Hour))

	count := func(collection string) int {
		t.Helper()
		rows, err := client.Collection(collection).Documents(ctx).GetAll()
		require.NoError(t, err)
		return len(rows)
	}
	lastTransfer := func() time.Time {
		t.Helper()
		stored, err := repo.ReadSystemConstantsConfig(ctx, nil)
		require.NoError(t, err)
		return stored.LastTransferCollectionHistoryBigquery
	}
	app := &WorkspaceApp{Configs: &Configs{Constants: constants}, Repository: repo, alertOwnerBot: moderatorbot.DummyMessageBot{}, nowFunc: func() time.Time { return now }}

	// 転送が失敗した日は、Firestore の履歴を削除せず、最終転送日時も更新しない。
	transfers := 0
	app.transferCollectionHistoryFunc = func(context.Context, option.ClientOption) error {
		transfers++
		return errSyntheticTransfer
	}
	err = app.BackupCollectionHistoryFromGcsToBigquery(ctx, nil)
	require.ErrorIs(t, err, errSyntheticTransfer)
	require.Equal(t, 1, transfers)
	require.Equal(t, expiredRawRows+len(retained), count(repository.LiveChatHistory))
	require.True(t, lastTransfer().Equal(previousTransfer))

	// 転送が成功した日は、生ライブチャット・行動ログ・注文履歴の期限切れの行をすべて削除し、境界ちょうど・期限内の行は残す。
	app.transferCollectionHistoryFunc = func(context.Context, option.ClientOption) error {
		transfers++
		return nil
	}
	err = app.BackupCollectionHistoryFromGcsToBigquery(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 2, transfers)
	for _, collection := range []string{repository.LiveChatHistory, repository.UserActivities, repository.OrderHistory} {
		rows, err := client.Collection(collection).Documents(ctx).GetAll()
		require.NoError(t, err)
		remaining := make([]string, 0, len(rows))
		for _, row := range rows {
			remaining = append(remaining, row.Ref.ID)
		}
		require.ElementsMatch(t, retained, remaining, collection)
	}
	require.True(t, lastTransfer().Equal(now))

	// 同じ日の再実行では、転送も削除も行わない。
	app.Configs.Constants.LastTransferCollectionHistoryBigquery = lastTransfer()
	create(repository.LiveChatHistory, "expired-after-run", repository.PublishedAtDocProperty, cutoff.Add(-time.Minute))
	app.transferCollectionHistoryFunc = func(context.Context, option.ClientOption) error {
		transfers++
		return nil
	}
	err = app.BackupCollectionHistoryFromGcsToBigquery(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 2, transfers)
	require.Equal(t, len(retained)+1, count(repository.LiveChatHistory))
}
