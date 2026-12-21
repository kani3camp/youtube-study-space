//go:build integration

package mypage

import (
	"context"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestUnlinkClearsUnusedLoginConfirmationsAndPreservesSupport(t *testing.T) {
	ctx := context.Background()
	service, store, minter, requestRef, challenge, supportID, now := supportAuthFixture(t)
	client := store.Client
	transactions := client.Collection("oauth-transactions")
	support, err := store.ReadVerified(ctx, supportID, now)
	require.NoError(t, err)
	uid := support.Channel.ID
	account := client.Collection("web-accounts").Doc(uid)
	bot := client.Collection("users").Doc(uid)
	request := client.Collection("support-requests").Doc(requestRef)
	receipt := client.Collection("support-request-ids").Doc(digest("development:" + support.Support.RequestID))
	for _, ref := range []*firestore.DocumentRef{
		account, bot, request, receipt, transactions.Doc(supportID),
		client.Collection("support-challenges").Doc(digest(challenge)),
		maintenanceRef(client),
	} {
		t.Cleanup(func() {
			_, err := ref.Delete(ctx)
			require.NoError(t, err)
		})
	}
	_, err = bot.Set(ctx, map[string]any{"total-study-sec": int64(600)})
	require.NoError(t, err)

	clock := now
	service.Now = func() time.Time { return clock }
	service.Maintenance = &MaintenanceGate{Client: client}
	store.MaintenanceEnabled = true
	_, _, err = SetMaintenance(ctx, client, false)
	require.NoError(t, err)

	absentID, absentRef := verifySyntheticLink(t, service, store, uid, "Synthetic pre-link confirmation")
	confirmSyntheticLink(t, service, store, uid, "Synthetic established link")
	original, err := store.ReadAccount(ctx, uid)
	require.NoError(t, err)
	require.NotEmpty(t, original.LinkGeneration)
	linkedID, linkedRef := verifySyntheticLink(t, service, store, uid, "Synthetic linked confirmation")
	unclassifiedID, _ := seedTransaction(t, service, "pending", now)
	t.Cleanup(func() {
		_, err := transactions.Doc(unclassifiedID).Delete(ctx)
		require.NoError(t, err)
	})
	otherID, _ := verifySyntheticLink(t, service, store, "UCsynthetic0000000000051", "Synthetic unrelated channel")
	absent, err := store.ReadVerified(ctx, absentID, now)
	require.NoError(t, err)
	require.NotNil(t, absent.VerifiedAccountCreatedAt)
	require.True(t, absent.VerifiedAccountCreatedAt.IsZero())
	linked, err := store.ReadVerified(ctx, linkedID, now)
	require.NoError(t, err)
	require.NotNil(t, linked.VerifiedAccountCreatedAt)
	require.False(t, linked.VerifiedAccountCreatedAt.IsZero())
	// purpose を記録する前の通常ログインも同じ用途として掃除する。
	_, err = transactions.Doc(linkedID).Update(ctx, []firestore.Update{{Path: "purpose", Value: firestore.Delete}})
	require.NoError(t, err)

	supportBefore, err := transactions.Doc(supportID).Get(ctx)
	require.NoError(t, err)
	requestBefore, err := request.Get(ctx)
	require.NoError(t, err)

	control, _, err := SetMaintenance(ctx, client, true)
	require.NoError(t, err)
	require.True(t, control.Enabled)
	_, _, err = service.Start(ctx, "", StartRequest{})
	require.Equal(t, "MAINTENANCE_ACTIVE", errorCode(err))
	result, err := service.ConfirmResult(ctx, linkedID, linkedRef)
	require.Equal(t, "MAINTENANCE_ACTIVE", errorCode(err))
	require.Empty(t, result.CustomToken)

	// 進行中処理の完了と対象 Auth ユーザーの無効化を確認した後に行う、
	// 手順書の Firestore 操作を架空データで検証する。
	_, err = account.Delete(ctx)
	require.NoError(t, err)
	removeUnlinkedLoginTransactions(t, client, uid)
	_, err = account.Get(ctx)
	require.Equal(t, codes.NotFound, status.Code(err))
	for _, confirmation := range [][2]string{{absentID, absentRef}, {linkedID, linkedRef}} {
		_, err := transactions.Doc(confirmation[0]).Get(ctx)
		require.Equal(t, codes.NotFound, status.Code(err))
		result, err := service.ConfirmResult(ctx, confirmation[0], confirmation[1])
		require.Equal(t, "OAUTH_TRANSACTION_REQUIRED", errorCode(err), "cleanup must remove the confirmation before expiry")
		require.Empty(t, result.CustomToken)
	}
	require.EqualValues(t, 1, minter.calls.Load())

	supportAfter, err := transactions.Doc(supportID).Get(ctx)
	require.NoError(t, err)
	require.Equal(t, supportBefore.Data(), supportAfter.Data())
	requestAfter, err := request.Get(ctx)
	require.NoError(t, err)
	require.Equal(t, requestBefore.Data(), requestAfter.Data())
	_, err = store.ReadVerified(ctx, otherID, clock)
	require.NoError(t, err)
	proof, err := service.ConfirmResult(ctx, supportID, support.ConfirmationRef)
	require.NoError(t, err)
	require.Equal(t, requestRef, proof.SupportRequestRef)
	require.NotEmpty(t, proof.RequestRef)
	require.Empty(t, proof.CustomToken)

	// 待機中もメンテナンスを維持する。経過時間は試験時計で表す。
	clock = now.Add(2 * time.Hour)
	_, _, err = SetMaintenance(ctx, client, false)
	require.NoError(t, err)
	_, err = service.CallbackWithPurpose(ctx, unclassifiedID, "synthetic-state", "synthetic-code", false)
	require.Equal(t, "OAUTH_TRANSACTION_EXPIRED", errorCode(err))
	confirmSyntheticLink(t, service, store, uid, "Synthetic post-unlink link")
	relinked, err := store.ReadAccount(ctx, uid)
	require.NoError(t, err)
	require.NotEmpty(t, relinked.LinkGeneration)
	require.NotEqual(t, original.LinkGeneration, relinked.LinkGeneration)
	for _, confirmation := range [][2]string{{absentID, absentRef}, {linkedID, linkedRef}} {
		result, err := service.ConfirmResult(ctx, confirmation[0], confirmation[1])
		require.Equal(t, "OAUTH_TRANSACTION_REQUIRED", errorCode(err))
		require.Empty(t, result.CustomToken)
	}
	require.EqualValues(t, 2, minter.calls.Load())
	record, err := bot.Get(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 600, record.Data()["total-study-sec"])
}

func removeUnlinkedLoginTransactions(t *testing.T, client *firestore.Client, uid string) {
	t.Helper()
	ctx := context.Background()
	docs, err := client.Collection("oauth-transactions").Where("channel.channelId", "==", uid).Documents(ctx).GetAll()
	require.NoError(t, err)
	for _, doc := range docs {
		var tx OAuthTransaction
		require.NoError(t, doc.DataTo(&tx))
		if transactionPurpose(tx) == "login" && tx.Support == nil {
			_, err := doc.Ref.Delete(ctx, firestore.LastUpdateTime(doc.UpdateTime))
			require.NoError(t, err)
		}
	}
}
