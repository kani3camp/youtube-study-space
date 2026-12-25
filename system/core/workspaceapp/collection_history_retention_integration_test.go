//go:build integration

package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"

	"app.modules/core/moderatorbot"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/internal/integrationtest"
)

var (
	errSyntheticTransfer = errors.New("synthetic BigQuery transfer failure")
	errSyntheticDelete   = errors.New("synthetic history deletion failure")
	errSyntheticRecord   = errors.New("synthetic last transfer update failure")
)

// failingHistoryRepository は、転送の後の削除か、最終転送日時の更新だけを失敗させる。
type failingHistoryRepository struct {
	repository.Repository
	deleteErr, recordErr error
}

func (r *failingHistoryRepository) DeleteDocRef(ctx context.Context, tx *firestore.Transaction, ref *firestore.DocumentRef) error {
	if r.deleteErr != nil {
		return r.deleteErr
	}
	return r.Repository.DeleteDocRef(ctx, tx, ref) //nolint:wrapcheck // 本物の結果をそのまま返す
}

func (r *failingHistoryRepository) UpdateLastTransferCollectionHistoryBigquery(ctx context.Context, timestamp time.Time) error {
	if r.recordErr != nil {
		return r.recordErr
	}
	return r.Repository.UpdateLastTransferCollectionHistoryBigquery(ctx, timestamp) //nolint:wrapcheck // 本物の結果をそのまま返す
}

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

// 前回の成功から日が空いた後の処理では、転送・削除・成功の記録がすべて終わってから、抜けた日をオーナーへ1回だけ知らせる。
// 途中で失敗してやり直しても重複しない。知らせても、
// 保持期間を過ぎた行の削除と最終転送日時の更新は、抜けがない日と同じように行うことを固定する。
func TestDailyBatchNotifiesMissedTransferDaysAndKeepsRetention(t *testing.T) {
	integrationtest.ResetFirestore(t)
	repo := integrationtest.NewFirestoreController(t)
	ctx := context.Background()
	client := repo.FirestoreClient()

	const retentionDays = 5
	now := time.Date(2026, 12, 14, 0, 1, 0, 0, timeutil.JapanLocation())
	cutoff := collectionHistoryRetentionCutoff(now, retentionDays)
	constants := repository.ConstantsConfigDoc{CollectionHistoryRetentionDays: retentionDays, LastTransferCollectionHistoryBigquery: now.AddDate(0, 0, -2)}
	_, err := client.Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(ctx, constants)
	require.NoError(t, err)
	for id, at := range map[string]time.Time{"expired": cutoff.Add(-time.Minute), "missed-day": now.AddDate(0, 0, -2)} {
		_, err := client.Collection(repository.UserActivities).Doc(id).Create(ctx, map[string]any{repository.TakenAtDocProperty: at})
		require.NoError(t, err)
	}

	owner := &recordingAlertBot{}
	failingRepo := &failingHistoryRepository{Repository: repo}
	var transferErr error
	run := func() error {
		stored, err := repo.ReadSystemConstantsConfig(ctx, nil)
		require.NoError(t, err)
		app := &WorkspaceApp{Configs: &Configs{Constants: stored}, Repository: failingRepo, alertOwnerBot: owner, nowFunc: func() time.Time { return now }}
		app.LogOwnerMessages()
		app.transferCollectionHistoryFunc = func(context.Context, option.ClientOption) error { return transferErr }
		return app.BackupCollectionHistoryFromGcsToBigquery(ctx, nil)
	}

	// 転送に失敗した間は、失敗の通知に任せ、抜けた日は知らせない。
	transferErr = errSyntheticTransfer
	require.ErrorIs(t, run(), errSyntheticTransfer)
	require.Empty(t, owner.Alerts())

	transferErr = nil
	failingRepo.deleteErr = errSyntheticDelete
	require.ErrorIs(t, run(), errSyntheticDelete)
	require.Empty(t, owner.Alerts())

	failingRepo.deleteErr, failingRepo.recordErr = nil, errSyntheticRecord
	require.ErrorIs(t, run(), errSyntheticRecord)
	require.Empty(t, owner.Alerts())

	failingRepo.recordErr = nil
	require.NoError(t, run())
	require.Len(t, owner.Alerts(), 1)
	require.Contains(t, owner.Alerts()[0], "2026-12-12（1日分）")

	rows, err := client.Collection(repository.UserActivities).Documents(ctx).GetAll()
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "missed-day", rows[0].Ref.ID)
	stored, err := repo.ReadSystemConstantsConfig(ctx, nil)
	require.NoError(t, err)
	require.True(t, stored.LastTransferCollectionHistoryBigquery.Equal(now))

	// 同じ日と、次の日の処理では、もう知らせない。
	require.NoError(t, run())
	now = now.AddDate(0, 0, 1)
	require.NoError(t, run())
	require.Len(t, owner.Alerts(), 1)
}

// 抜けた日の知らせを送るのは成功の記録の後で、送信に失敗しても日次の処理は成功のまま終わることを固定する。
func TestDailyBatchSucceedsWhenMissedTransferNoticeFails(t *testing.T) {
	integrationtest.ResetFirestore(t)
	repo := integrationtest.NewFirestoreController(t)
	ctx := context.Background()

	now := time.Date(2026, 12, 14, 0, 1, 0, 0, timeutil.JapanLocation())
	constants := repository.ConstantsConfigDoc{CollectionHistoryRetentionDays: 5, LastTransferCollectionHistoryBigquery: now.AddDate(0, 0, -2)}
	_, err := repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(ctx, constants)
	require.NoError(t, err)
	lastTransfer := func() time.Time {
		t.Helper()
		stored, err := repo.ReadSystemConstantsConfig(ctx, nil)
		require.NoError(t, err)
		return stored.LastTransferCollectionHistoryBigquery
	}

	attempts := 0
	owner := sendMessageFunc(func() error {
		attempts++
		require.True(t, lastTransfer().Equal(now), "成功の記録より先に知らせを送っている")
		return errors.New("synthetic Discord failure")
	})
	app := &WorkspaceApp{Configs: &Configs{Constants: constants}, Repository: repo, alertOwnerBot: owner, nowFunc: func() time.Time { return now }}
	app.transferCollectionHistoryFunc = func(context.Context, option.ClientOption) error { return nil }

	require.NoError(t, app.BackupCollectionHistoryFromGcsToBigquery(ctx, nil))
	require.Equal(t, 1, attempts)
	require.True(t, lastTransfer().Equal(now))
}

type sendMessageFunc func() error

func (f sendMessageFunc) SendMessage(context.Context, string) error { return f() }

func (f sendMessageFunc) SendMessageWithError(context.Context, string, error) error { return f() }
