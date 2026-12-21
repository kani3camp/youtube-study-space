//go:build integration

package mypage

import (
	"context"
	"net/url"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"app.modules/core/serviceaccess"
	"app.modules/core/supportdelete"

	"cloud.google.com/go/firestore"
	"cloud.google.com/go/firestore/apiv1/firestorepb"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

func TestSupportDeletionStartsBeforeAndAfterOAuthTTL(t *testing.T) {
	beforeDeadline, atDeadline, afterDeadline := -time.Microsecond, time.Duration(0), time.Microsecond
	scenarios := []struct {
		name           string
		age            time.Duration
		removeDocument bool
		deadlineDelta  *time.Duration
	}{
		{name: "before_expiration", age: 5 * time.Minute},
		{name: "at_expiration_with_document", age: 10 * time.Minute},
		{name: "after_expiration_with_document", age: 11 * time.Minute},
		{name: "within_SLA_after_TTL_removal", age: 48 * time.Hour, removeDocument: true},
		{name: "just_before_deadline", age: 48 * time.Hour, removeDocument: true, deadlineDelta: &beforeDeadline},
		{name: "at_deadline", age: 48 * time.Hour, removeDocument: true, deadlineDelta: &atDeadline},
		{name: "just_after_deadline", age: 48 * time.Hour, removeDocument: true, deadlineDelta: &afterDeadline},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			ctx := context.Background()
			auth, store, provider, minter, now := authTestService(t)
			createdAt := now.Add(-scenario.age)
			acceptedAt := createdAt.Add(-time.Hour)
			if scenario.deadlineDelta != nil {
				acceptedAt = now.Add(-7 * 24 * time.Hour).Add(-*scenario.deadlineDelta)
			}
			deleteBy := acceptedAt.Add(7 * 24 * time.Hour)

			requestID, err := opaque()
			require.NoError(t, err)
			targetChannel := "UC" + requestID[:22]
			provider.channels[0].ID = targetChannel
			auth.Support = &FirestoreSupportStore{Client: store.Client, Environment: "development"}
			requestRef, challenge, err := auth.Support.Create(ctx, requestID, targetChannel, SupportDelete, acceptedAt, createdAt)
			require.NoError(t, err)
			auth.Now = func() time.Time { return createdAt }
			started, oauthID, err := auth.Start(ctx, "", StartRequest{
				PrivacyPolicyVersion: auth.Policy.Privacy, PrivacyAccepted: true,
				TermsVersion: auth.Policy.Terms, TermsAccepted: true, SupportChallenge: &challenge,
			})
			require.NoError(t, err)
			redirect, err := url.Parse(started.AuthorizationURL)
			require.NoError(t, err)
			require.NoError(t, auth.Callback(ctx, oauthID, redirect.Query().Get("state"), "synthetic-code", false))

			// Firestore rounds down to microseconds. The stored binding must survive the read.
			auth.Now = func() time.Time { return createdAt.Add(time.Minute + 123*time.Nanosecond) }
			channel, err := auth.Channel(ctx, oauthID)
			require.NoError(t, err)
			confirmed, err := auth.ConfirmResult(ctx, oauthID, channel.ConfirmationRef)
			require.NoError(t, err)
			require.EqualValues(t, 0, minter.calls.Load())
			require.Equal(t, "support", confirmed.Purpose)
			require.Equal(t, requestRef, confirmed.SupportRequestRef)

			receiptDoc := store.Client.Collection("support-requests").Doc(requestRef)
			verified, err := receiptDoc.Get(ctx)
			require.NoError(t, err)
			var receipt SupportRequest
			require.NoError(t, verified.DataTo(&receipt))
			require.Equal(t, "verified", receipt.Status)
			require.Equal(t, confirmed.RequestRef, receipt.ProofRef)
			require.NotNil(t, receipt.DeleteVerification)
			require.Len(t, verified.Data()["deleteVerification"], 5)
			require.Equal(t, oauthID, receipt.OAuthTransactionID)
			require.True(t, receipt.AcceptedAt.Equal(acceptedAt))
			require.True(t, receipt.DeleteBy.Equal(deleteBy))
			require.Equal(t, "SUPPORT_CHALLENGE_INVALID", errorCode(func() error {
				_, err := auth.Support.Resolve(ctx, challenge, now)
				return err
			}()))

			oauthDoc := store.Client.Collection("oauth-transactions").Doc(oauthID)
			doc, err := oauthDoc.Get(ctx)
			require.NoError(t, err)
			var oauth OAuthTransaction
			require.NoError(t, doc.DataTo(&oauth))
			require.Equal(t, "consumed", oauth.Status)
			require.Empty(t, oauth.Support.ChallengeHash)
			require.True(t, oauth.ExpiresAt.Equal(createdAt.Add(10*time.Minute)))
			require.True(t, oauth.ConsumedAt.Before(oauth.ExpiresAt))
			require.Equal(t, scenario.age < 10*time.Minute, now.Before(oauth.ExpiresAt))
			if scenario.removeDocument {
				_, err := oauthDoc.Delete(ctx)
				require.NoError(t, err)
				_, err = oauthDoc.Get(ctx)
				require.Equal(t, codes.NotFound, status.Code(err))
			}

			target := supportdelete.Target{Environment: "development", ProjectID: "demo-youtube-study-space-ci", ChannelID: targetChannel}
			execution := supportdelete.Start{
				Selector: supportdelete.Selector{Target: target, RequestRef: requestRef, ExecutionRef: digest(requestID + "execution"), ProofRef: confirmed.RequestRef},
				Manifest: supportdelete.Manifest{Ref: digest("synthetic-fleet"), Mode: "emulator"}, OwnerRef: digest(requestID + "owner"), Now: now,
			}
			t.Cleanup(func() {
				for _, r := range []*firestore.DocumentRef{
					receiptDoc, oauthDoc,
					store.Client.Collection("support-request-ids").Doc(digest(target.Environment + ":" + requestID)),
					store.Client.Collection(supportDeleteClaims).Doc(confirmed.RequestRef),
					store.Client.Collection(supportDeleteExecutions).Doc(execution.Selector.ExecutionRef),
					store.Client.Collection(serviceaccess.Collection).Doc(targetChannel),
				} {
					_, err := r.Delete(ctx)
					require.NoError(t, err)
				}
			})
			report, err := BuildDryRun(ctx, DryRunSelector{Environment: target.Environment, ExpectedProject: target.ProjectID, RequestRef: requestRef, Purpose: SupportDelete, Now: now}, &FirestoreDryRunReader{Client: store.Client})
			require.NoError(t, err)
			require.False(t, report.ExecutionAuthorized)
			require.Equal(t, !now.Before(deleteBy), report.Overdue)
			require.True(t, report.DeleteBy.Equal(deleteBy))
			require.Equal(t, "verified", report.ProofTrace)

			deletion := &FirestoreDeletionStore{Client: store.Client}
			result, err := deletion.Acquire(ctx, execution)
			require.NoError(t, err)
			require.EqualValues(t, 1, result.Revision)
			require.True(t, result.AcceptedAt.Equal(acceptedAt))
			require.True(t, result.DeleteBy.Equal(deleteBy))
			if scenario.name == "within_SLA_after_TTL_removal" {
				result = advanceDeletion(t, deletion, result, len(supportdelete.Steps()), now)
				require.NoError(t, deletion.Finalize(ctx, result, now))
				doc, err := receiptDoc.Get(ctx)
				require.NoError(t, err)
				require.True(t, deletionComplete(doc))
				require.NotContains(t, doc.Data(), "deleteVerification")
				_, err = deletion.Acquire(ctx, execution)
				require.ErrorIs(t, err, supportdelete.ErrCompleted)
			}
		})
	}
}

func TestDeleteVerificationRejectsExpiredOrWithdrawnChallenge(t *testing.T) {
	for _, name := range []string{"oauth_expires_at_10_minutes", "challenge_expires_at_24_hours", "challenge_index_removed", "request_index_removed"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			auth, store, provider, minter, now := authTestService(t)
			requestID, err := opaque()
			require.NoError(t, err)
			provider.channels[0].ID = "UC" + requestID[:22]
			auth.Support = &FirestoreSupportStore{Client: store.Client, Environment: "development"}
			requestRef, challenge, err := auth.Support.Create(ctx, requestID, provider.channels[0].ID, SupportDelete, now, now)
			require.NoError(t, err)
			startAt, confirmAt := now.Add(23*time.Hour+59*time.Minute), now.Add(24*time.Hour)
			wantCode := "SUPPORT_CHALLENGE_INVALID"
			if name == "oauth_expires_at_10_minutes" {
				startAt, confirmAt = now, now.Add(10*time.Minute)
				wantCode = "OAUTH_TRANSACTION_EXPIRED"
			}
			auth.Now = func() time.Time { return startAt }
			started, oauthID, err := auth.Start(ctx, "", StartRequest{
				PrivacyPolicyVersion: auth.Policy.Privacy, PrivacyAccepted: true,
				TermsVersion: auth.Policy.Terms, TermsAccepted: true, SupportChallenge: &challenge,
			})
			require.NoError(t, err)
			redirect, err := url.Parse(started.AuthorizationURL)
			require.NoError(t, err)
			require.NoError(t, auth.Callback(ctx, oauthID, redirect.Query().Get("state"), "synthetic-code", false))
			channel, err := auth.Channel(ctx, oauthID)
			require.NoError(t, err)
			receipt := store.Client.Collection("support-requests").Doc(requestRef)
			oauth := store.Client.Collection("oauth-transactions").Doc(oauthID)
			challengeIndex := store.Client.Collection("support-challenges").Doc(digest(challenge))
			requestIndex := store.Client.Collection("support-request-ids").Doc(digest("development:" + requestID))
			t.Cleanup(func() {
				for _, ref := range []*firestore.DocumentRef{receipt, oauth, challengeIndex, requestIndex} {
					_, err := ref.Delete(ctx)
					require.NoError(t, err)
				}
			})
			switch name {
			case "challenge_index_removed":
				_, err := challengeIndex.Delete(ctx)
				require.NoError(t, err)
				confirmAt = startAt
			case "request_index_removed":
				_, err := requestIndex.Delete(ctx)
				require.NoError(t, err)
				confirmAt = startAt
			}
			auth.Now = func() time.Time { return confirmAt }
			_, err = auth.ConfirmResult(ctx, oauthID, channel.ConfirmationRef)
			require.Equal(t, wantCode, errorCode(err))
			doc, err := receipt.Get(ctx)
			require.NoError(t, err)
			require.Equal(t, "awaiting_proof", doc.Data()["status"])
			require.NotContains(t, doc.Data(), "deleteVerification")
			doc, err = oauth.Get(ctx)
			require.NoError(t, err)
			require.Equal(t, "channel_verified", doc.Data()["status"])
			require.Zero(t, minter.calls.Load())
		})
	}
}

// The emulator recognizes this fixed marker for server SDK calls.
type rollbackEmulatorCredentials struct{}

func (rollbackEmulatorCredentials) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer owner"}, nil
}

func (rollbackEmulatorCredentials) RequireTransportSecurity() bool { return false }

func TestSupportDeleteTransactionsRollbackTheirWritesOnCommitRejection(t *testing.T) {
	service, normal, _, _, now := authTestService(t)
	ctx := context.Background()
	project := "demo-youtube-study-space-ci"
	requestID, err := opaque()
	require.NoError(t, err)
	channel := "UC" + requestID[:22]
	intake := &FirestoreSupportStore{Client: normal.Client, Environment: "development"}
	requestRef, challenge, err := intake.Create(ctx, requestID, channel, SupportDelete, now, now)
	require.NoError(t, err)
	binding, err := intake.Resolve(ctx, challenge, now)
	require.NoError(t, err)
	oauthID, proofRef := digest(requestID+"oauth"), digest(requestID+"proof")
	oauth := OAuthTransaction{
		Purpose: "support", Status: "channel_verified", Support: &binding, Channel: Channel{ID: channel},
		CreatedAt: now, VerifiedAt: now, ExpiresAt: now.Add(10 * time.Minute),
		PrivacyPolicyVersion: service.Policy.Privacy, TermsVersion: service.Policy.Terms, ConfirmationRef: digest(requestID + "confirmation"),
	}
	require.NoError(t, normal.CreateSupport(ctx, oauthID, "", oauth, "development", now))
	start := supportdelete.Start{
		Selector: supportdelete.Selector{
			Target:     supportdelete.Target{Environment: "development", ProjectID: project, ChannelID: channel},
			RequestRef: requestRef, ProofRef: proofRef, ExecutionRef: digest(requestID + "execution"),
		},
		Manifest: supportdelete.Manifest{Ref: digest("synthetic-manifest"), Mode: "emulator"},
		OwnerRef: digest(requestID + "owner"), Now: now.Add(48 * time.Hour),
	}
	receiptDoc := normal.Client.Collection("support-requests").Doc(requestRef)
	oauthDoc := normal.Client.Collection("oauth-transactions").Doc(oauthID)
	challengeDoc := normal.Client.Collection("support-challenges").Doc(digest(challenge))
	indexDoc := normal.Client.Collection("support-request-ids").Doc(digest("development:" + requestID))
	claimDoc := normal.Client.Collection(supportDeleteClaims).Doc(proofRef)
	executionDoc := normal.Client.Collection(supportDeleteExecutions).Doc(start.Selector.ExecutionRef)
	guardDoc := normal.Client.Collection(serviceaccess.Collection).Doc(channel)
	t.Cleanup(func() {
		for _, ref := range []*firestore.DocumentRef{receiptDoc, oauthDoc, challengeDoc, indexDoc, claimDoc, executionDoc, guardDoc} {
			_, err := ref.Delete(ctx)
			require.NoError(t, err)
		}
	})

	// Append a failing create to the actual emulator commit after all normal writes.
	var rejected atomic.Int32
	conn, err := grpc.NewClient(os.Getenv("FIRESTORE_EMULATOR_HOST"),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithPerRPCCredentials(rollbackEmulatorCredentials{}),
		grpc.WithUnaryInterceptor(func(ctx context.Context, method string, request, reply any, conn *grpc.ClientConn, invoke grpc.UnaryInvoker, options ...grpc.CallOption) error {
			if commit, ok := request.(*firestorepb.CommitRequest); ok && len(commit.Writes) > 0 {
				commit.Writes = append(commit.Writes, &firestorepb.Write{
					Operation:       &firestorepb.Write_Update{Update: &firestorepb.Document{Name: indexDoc.Path}},
					CurrentDocument: &firestorepb.Precondition{ConditionType: &firestorepb.Precondition_Exists{Exists: false}},
				})
				err := invoke(ctx, method, request, reply, conn, options...)
				if status.Code(err) == codes.AlreadyExists {
					rejected.Add(1)
				}
				return err
			}
			return invoke(ctx, method, request, reply, conn, options...)
		}),
	)
	require.NoError(t, err)
	client, err := firestore.NewClient(ctx, project, option.WithGRPCConn(conn))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	brokenAuth := &FirestoreAuthStore{Client: client}
	confirmAt := now.Add(time.Minute)
	before := make(map[*firestore.DocumentRef]time.Time)
	for _, ref := range []*firestore.DocumentRef{receiptDoc, oauthDoc, challengeDoc, indexDoc} {
		doc, err := ref.Get(ctx)
		require.NoError(t, err)
		before[ref] = doc.UpdateTime
	}
	err = brokenAuth.ConsumeSupport(ctx, oauthID, oauth.ConfirmationRef, service.Policy, "development", proofRef, confirmAt)
	require.Equal(t, codes.AlreadyExists, status.Code(err), "%v", err)
	require.EqualValues(t, 1, rejected.Load())
	for ref, version := range before {
		doc, err := ref.Get(ctx)
		require.NoError(t, err)
		require.Equal(t, version, doc.UpdateTime, ref.Parent.ID)
	}
	require.NoError(t, normal.ConsumeSupport(ctx, oauthID, oauth.ConfirmationRef, service.Policy, "development", proofRef, confirmAt))
	_, err = oauthDoc.Delete(ctx)
	require.NoError(t, err)

	_, err = (&FirestoreDeletionStore{Client: client}).Acquire(ctx, start)
	require.ErrorIs(t, err, supportdelete.ErrUnavailable)
	require.EqualValues(t, 2, rejected.Load())
	for _, ref := range []*firestore.DocumentRef{claimDoc, executionDoc, guardDoc} {
		_, err := ref.Get(ctx)
		require.Equal(t, codes.NotFound, status.Code(err), ref.Parent.ID)
	}
	_, err = (&FirestoreDeletionStore{Client: normal.Client}).Acquire(ctx, start)
	require.NoError(t, err)
}
