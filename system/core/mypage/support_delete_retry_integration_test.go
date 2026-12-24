//go:build integration

package mypage

import (
	"context"
	"net/url"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/repository"
	"app.modules/core/serviceaccess"
	"app.modules/core/supportdelete"
)

// ConfirmResult が確認時刻を取得した後、受付の確定前に別タブの処理を挟む。
type interleavedSupportStore struct {
	*FirestoreAuthStore
	beforeConsume func()
}

func (s *interleavedSupportStore) ConsumeSupport(ctx context.Context, id, confirmation string, policy Policy, environment, proof string, now time.Time) error {
	s.beforeConsume()
	return s.FirestoreAuthStore.ConsumeSupport(ctx, id, confirmation, policy, environment, proof, now)
}

func TestDeletionAfterSupportChannelSelectionRetry(t *testing.T) {
	for _, tc := range []struct {
		name           string
		sameBrowser    bool
		expired        bool
		removeAttempt  bool
		removeProof    bool
		checkOwnership bool
		interleave     bool
		reissue        bool
		earlyCallback  bool
		addReceipt     bool
	}{
		{name: "same_browser_before_ttl", sameBrowser: true},
		{name: "separate_tab_before_ttl", checkOwnership: true},
		{name: "same_browser_expired_but_present", sameBrowser: true, expired: true},
		{name: "separate_tab_proof_removed_attempt_present", expired: true, removeProof: true},
		{name: "separate_tab_after_ttl", expired: true, removeAttempt: true, removeProof: true},
		{name: "interleaved_with_other_receipt", interleave: true, addReceipt: true},
		{name: "interleaved_before_ttl", interleave: true, checkOwnership: true},
		{name: "interleaved_expired_but_present", interleave: true, expired: true},
		{name: "interleaved_only_proof_removed", interleave: true, expired: true, removeProof: true},
		{name: "interleaved_after_reissue", interleave: true, reissue: true, earlyCallback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			auth, authStore, provider, minter, now := authTestService(t)
			client := authStore.Client
			if tc.expired {
				now = now.Add(-11 * time.Minute)
			}
			auth.Now = func() time.Time { return now }
			auth.Support = &FirestoreSupportStore{Client: client, Environment: "development"}
			seed, err := opaque()
			require.NoError(t, err)
			target := "UC" + seed[:22]
			accepted := now.Add(-24 * time.Hour)
			requestID := "retry-" + seed
			requestRef, challenge, err := auth.Support.Create(ctx, requestID, target, SupportDelete, accepted, now)
			require.NoError(t, err)

			_, other, otherProof := deletionFixture(t)
			otherChannel := other.Selector.Target.ChannelID
			otherUser := client.Collection(repository.USERS).Doc(otherChannel)
			user := client.Collection(repository.USERS).Doc(target)
			for _, ref := range []*firestore.DocumentRef{user, otherUser} {
				_, err = ref.Set(ctx, map[string]any{"total-study-sec": 1})
				require.NoError(t, err)
			}
			request := StartRequest{
				PrivacyAccepted: true, TermsAccepted: true, PrivacyPolicyVersion: auth.Policy.Privacy,
				TermsVersion: auth.Policy.Terms, SupportChallenge: &challenge,
			}
			begin := func(previous string) (StartResponse, string, string) {
				t.Helper()
				response, id, err := auth.Start(ctx, previous, request)
				require.NoError(t, err)
				u, err := url.Parse(response.AuthorizationURL)
				require.NoError(t, err)
				return response, id, u.Query().Get("state")
			}
			callback := func(id, state, channel string) {
				t.Helper()
				provider.channels = []Channel{{ID: channel, DisplayName: "Synthetic Channel"}}
				now = now.Add(time.Second)
				purpose, err := auth.CallbackWithPurpose(ctx, id, state, "synthetic-code", false)
				require.NoError(t, err)
				require.Equal(t, "support", purpose)
			}

			_, first, state := begin("")
			callback(first, state, otherChannel)
			_, err = auth.Channel(ctx, first)
			require.Equal(t, "SUPPORT_CHANNEL_MISMATCH", errorCode(err))
			previous, firstStatus := "", "channel_verified"
			if tc.sameBrowser {
				previous, firstStatus = first, "failed"
			}
			now = now.Add(time.Second)
			if tc.reissue {
				challenge, err = auth.Support.Reissue(ctx, requestRef, now)
				require.NoError(t, err)
			}
			proofStart, second, state := begin(previous)
			callback(second, state, target)
			channel, err := auth.Channel(ctx, second)
			require.NoError(t, err)
			var third, thirdState string
			ids := []string{first, second}
			if tc.interleave {
				auth.Store = &interleavedSupportStore{authStore, func() {
					now = now.Add(time.Second)
					_, third, thirdState = begin("")
					if tc.reissue {
						// 同じチャレンジを別タブから並行して開き、未完了のまま残す。
						type attempt struct {
							id  string
							err error
						}
						results := make(chan attempt, 2)
						for range 2 {
							go func() {
								_, id, err := auth.Start(ctx, "", request)
								results <- attempt{id, err}
							}()
						}
						pending := []attempt{<-results, <-results}
						for _, a := range pending {
							require.NoError(t, a.err)
							ids = append(ids, a.id)
						}
					}
					if tc.earlyCallback {
						callback(third, thirdState, otherChannel)
					}
				}}
			}
			confirmed, err := auth.ConfirmResult(ctx, second, channel.ConfirmationRef)
			require.NoError(t, err)
			require.Equal(t, requestRef, confirmed.SupportRequestRef)
			require.Empty(t, confirmed.CustomToken)
			require.Zero(t, minter.calls.Load())

			selector := supportdelete.Selector{
				Target:     supportdelete.Target{Environment: "development", ProjectID: "demo-youtube-study-space-ci", ChannelID: target},
				RequestRef: requestRef, ProofRef: confirmed.RequestRef, ExecutionRef: digest(seed + "execution"),
			}
			oauth := client.Collection("oauth-transactions")
			firstDoc, err := oauth.Doc(first).Get(ctx)
			require.NoError(t, err)
			require.Equal(t, firstStatus, firstDoc.Data()["status"])
			receipt := client.Collection("support-requests").Doc(requestRef)
			if tc.interleave {
				ids = append(ids, third)
				if !tc.earlyCallback {
					callback(third, thirdState, otherChannel)
				}
				_, err = auth.Channel(ctx, third)
				require.Equal(t, "SUPPORT_CHALLENGE_INVALID", errorCode(err))
				attempt, err := oauth.Doc(third).Get(ctx)
				require.NoError(t, err)
				verified, err := receipt.Get(ctx)
				require.NoError(t, err)
				require.True(t, attempt.CreateTime.Before(verified.UpdateTime))
				var started OAuthTransaction
				var record SupportRequest
				require.NoError(t, attempt.DataTo(&started))
				require.NoError(t, verified.DataTo(&record))
				require.True(t, started.CreatedAt.After(*record.VerifiedAt))
				_, _, err = auth.Start(ctx, "", request)
				require.Equal(t, "SUPPORT_CHALLENGE_INVALID", errorCode(err))
			}
			t.Cleanup(func() {
				for _, id := range ids {
					_, err := oauth.Doc(id).Delete(ctx)
					require.NoError(t, err)
				}
				for _, ref := range []*firestore.DocumentRef{
					receipt, user, otherUser,
					client.Collection("support-request-ids").Doc(digest("development:" + requestID)),
					client.Collection(serviceaccess.Collection).Doc(target),
					client.Collection(supportDeleteClaims).Doc(selector.ProofRef),
					client.Collection(supportDeleteExecutions).Doc(selector.ExecutionRef),
					client.Collection(currentAuthTargets).Doc(selector.ExecutionRef),
					client.Collection(supportOperatorAudit).Doc(digest("delete-finalized:" + selector.ExecutionRef)),
				} {
					_, err := ref.Delete(ctx)
					require.NoError(t, err)
				}
			})
			if tc.expired {
				now = proofStart.ExpiresAt.Add(time.Minute)
			}
			if tc.removeProof {
				_, err = oauth.Doc(second).Delete(ctx)
				require.NoError(t, err)
			}
			if tc.removeAttempt {
				_, err = oauth.Doc(first).Delete(ctx)
				require.NoError(t, err)
			}

			report, err := BuildDryRun(ctx, DryRunSelector{Environment: "development", ExpectedProject: selector.Target.ProjectID, RequestRef: requestRef, Purpose: SupportDelete, Now: now}, &FirestoreDryRunReader{Client: client})
			require.NoError(t, err)
			require.Equal(t, "verified", string(report.ProofTrace))
			require.False(t, report.ExecutionAuthorized)
			store := &FirestoreDeletionStore{Client: client}
			start := supportdelete.Start{
				Selector: selector, Manifest: supportdelete.Manifest{Ref: digest("synthetic-complete-fleet"), Mode: "emulator"},
				OwnerRef: digest(seed + "owner"), Now: now,
			}
			otherReceipt := client.Collection("support-requests").Doc(other.Selector.RequestRef)
			preserveOther := requireUnchangedDeletionDocs(t, client, otherUser, otherReceipt, oauth.Doc(otherProof))
			if tc.checkOwnership {
				// B のチャンネル検索から A の試行が見えても、B の実行では消去できない。
				e, err := store.Acquire(ctx, other)
				require.NoError(t, err)
				e = advanceDeletion(t, store, e, 8, other.Now)
				source := &FirestoreDeletionEffects{Store: store, RestoreGuard: deletionFixtureEffects{}, Clock: func() time.Time { return other.Now }}
				preserveAttempts := requireUnchangedDeletionDocs(t, client, receipt, oauth.Doc(first), oauth.Doc(second))
				_, err = source.Apply(ctx, supportdelete.NewOperation(e, other.Now))
				require.ErrorIs(t, err, supportdelete.ErrConflict)
				preserveAttempts()
			}
			adapter, identity := currentAdapterForStart(t, store, start)
			engine := supportdelete.Engine{Store: store, Effects: adapter, Clock: adapter.Clock, Manifest: start.Manifest}
			if tc.addReceipt {
				refs := createOtherDeletionReceipt(t, store, start)
				requireDeletionBlockedBeforeErasure(t, adapter, start, identity, append(refs, user, oauth.Doc(first), oauth.Doc(second), oauth.Doc(third))...)
				preserveOther()
				return
			}
			if tc.checkOwnership {
				// 同じ内容でも確認確定後に新しく書かれた文書の帰属は認めない。
				copyRef := oauth.Doc(digest(seed + "copy"))
				_, err = copyRef.Create(ctx, firstDoc.Data())
				require.NoError(t, err)
				if tc.interleave {
					// 取消からの復旧は確保済みの受付に新しい試行を追加できる理由にならない。
					for _, status := range []string{"cancelled", "verified"} {
						_, err = receipt.Update(ctx, []firestore.Update{{Path: "status", Value: status}})
						require.NoError(t, err)
					}
				}
				preserve := requireUnchangedDeletionDocs(t, client, user, copyRef, receipt, oauth.Doc(first), oauth.Doc(second))
				_, err = engine.Run(ctx, selector, start.OwnerRef)
				require.ErrorIs(t, err, supportdelete.ErrConflict)
				preserve()
				_, err = copyRef.Delete(ctx)
				require.NoError(t, err)
				for _, change := range []firestore.Update{
					{Path: "confirmationRef", Value: ""},
					{Path: "createdAt", Value: now.Add(time.Second)},
					{Path: "verifiedAt", Value: firstDoc.Data()["expiresAt"]},
					{Path: "stateHash", Value: firestore.Delete},
					{Path: "channel.channelId", Value: ""},
					{Path: "support.requestId", Value: "different-receipt"},
					{Path: "support.requestRef", Value: other.Selector.RequestRef},
					{Path: "consumedAt", Value: firestore.Delete},
					{Path: "consumedAt", Value: now},
				} {
					_, err = oauth.Doc(first).Update(ctx, []firestore.Update{change})
					require.NoError(t, err)
					preserved := requireUnchangedDeletionDocs(t, client, user, receipt, oauth.Doc(first), oauth.Doc(second))
					out, err := engine.Run(ctx, selector, start.OwnerRef)
					require.ErrorIs(t, err, supportdelete.ErrConflict, change.Path)
					require.Equal(t, "WORKFLOW_BLOCKED", out.Code)
					require.Zero(t, identity.deletes)
					preserved()
					_, err = oauth.Doc(first).Set(ctx, firstDoc.Data())
					require.NoError(t, err)
				}
			}
			out, err := engine.Run(ctx, selector, start.OwnerRef)
			e, acquireErr := store.Acquire(ctx, start)
			require.NoError(t, acquireErr)
			_, readErr := user.Get(ctx)
			require.Equal(t, codes.NotFound, status.Code(readErr))
			preserveOther()
			require.ErrorIs(t, err, ErrDeletionGate, "expected writer-resume gate, got %s at cursor %d", out.Code, e.Cursor)
			require.Equal(t, supportdelete.ResumeStart(), e.Cursor)
			require.Equal(t, accepted.Add(7*24*time.Hour), e.DeleteBy)
			require.Equal(t, 1, identity.deletes)
			now = adapter.Clock().Add(time.Second)
			adapter.Clock = func() time.Time { return now }
			engine.Clock = adapter.Clock
			adapter.Gates.WritersResumedAt = now
			out, err = engine.Run(ctx, selector, start.OwnerRef)
			require.NoError(t, err)
			require.Equal(t, "COMPLETED", out.Code)
			out, err = engine.Run(ctx, selector, start.OwnerRef)
			require.NoError(t, err)
			require.Equal(t, "COMPLETED", out.Code)
			require.Equal(t, 1, identity.deletes)
			for _, id := range ids {
				_, err = oauth.Doc(id).Get(ctx)
				require.Equal(t, codes.NotFound, status.Code(err))
			}
			control, err := (&serviceaccess.FirestoreStore{Client: client}).Read(ctx, target)
			require.NoError(t, err)
			require.False(t, control.Control.PrivacyDeletion.Active)
			preserveOther()
		})
	}
}

func TestDeletionOAuthPreflightChecksLaterPagesBeforeErasure(t *testing.T) {
	ctx := context.Background()
	attempts := make(map[string]string)
	var last string
	for range 102 {
		id, err := opaque()
		require.NoError(t, err)
		attempts[id] = "processing"
		last = max(last, id)
	}
	s, start, _ := deletionFixtureWithAttempts(t, attempts)
	adapter, identity := currentAdapterForStart(t, s, start)
	engine := supportdelete.Engine{Store: s, Effects: adapter, Clock: adapter.Clock, Manifest: start.Manifest}
	user := s.Client.Collection(repository.USERS).Doc(start.Selector.Target.ChannelID)
	_, err := user.Set(ctx, map[string]any{"total-study-sec": 1})
	require.NoError(t, err)
	ref := s.Client.Collection("oauth-transactions").Doc(last)
	_, err = ref.Update(ctx, []firestore.Update{{Path: "status", Value: "consumed"}})
	require.NoError(t, err)
	unchanged := requireUnchangedDeletionDocs(t, s.Client, ref, user)
	_, err = engine.Run(ctx, start.Selector, start.OwnerRef)
	require.ErrorIs(t, err, supportdelete.ErrConflict)
	unchanged()
	require.Zero(t, identity.deletes)
	_, err = ref.Update(ctx, []firestore.Update{{Path: "status", Value: "processing"}})
	require.NoError(t, err)
	_, err = engine.Run(ctx, start.Selector, start.OwnerRef)
	require.ErrorIs(t, err, ErrDeletionGate)
	_, err = ref.Get(ctx)
	require.Equal(t, codes.NotFound, status.Code(err))
}

func TestDeletionRetryResumesCheckpointWithoutCommitTime(t *testing.T) {
	ctx := context.Background()
	attempt, err := opaque()
	require.NoError(t, err)
	s, start, proof := deletionFixtureWithAttempts(t, map[string]string{attempt: "processing"})
	e, err := s.Acquire(ctx, start)
	require.NoError(t, err)
	e = advanceDeletion(t, s, e, 8, start.Now)
	receipt, err := s.Client.Collection("support-requests").Doc(e.Selector.RequestRef).Get(ctx)
	require.NoError(t, err)
	var value SupportRequest
	require.NoError(t, receipt.DataTo(&value))
	// 受付の内容だけを固定していた形式を復元する。
	old := s.deletionBindingFor(e.Selector, value, "")
	checkpoint := s.Client.Collection(supportDeleteExecutions).Doc(e.Selector.ExecutionRef)
	_, err = checkpoint.Update(ctx, []firestore.Update{{Path: "receiptBinding", Value: map[string]string{"receipt": old.Receipt, "legacyProof": ""}}})
	require.NoError(t, err)
	oauth := s.Client.Collection("oauth-transactions")
	auth := &FirestoreAuthStore{Client: s.Client}
	err = auth.Verify(ctx, attempt, Channel{ID: "UC" + attempt[:22], DisplayName: "Synthetic"}, digest(attempt+"confirm"), start.Now)
	require.NoError(t, err)
	start.Now = start.Now.Add(time.Hour)
	_, err = oauth.Doc(proof).Delete(ctx)
	require.NoError(t, err)
	resumed, err := s.Acquire(ctx, start)
	require.NoError(t, err)
	require.Equal(t, e, resumed)
	adapter := &FirestoreDeletionEffects{Store: s, RestoreGuard: deletionFixtureEffects{}, Clock: func() time.Time { return start.Now }}
	_, err = adapter.Apply(ctx, supportdelete.NewOperation(resumed, start.Now))
	require.NoError(t, err)
	_, err = oauth.Doc(attempt).Get(ctx)
	require.Equal(t, codes.NotFound, status.Code(err))
}
