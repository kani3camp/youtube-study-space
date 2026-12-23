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

	"app.modules/core/repository"
	"app.modules/core/serviceaccess"
	"app.modules/core/supportdelete"
)

func requireUnchangedDeletionDocs(t *testing.T, client *firestore.Client, refs ...*firestore.DocumentRef) func() {
	t.Helper()
	ctx := context.Background()
	before, err := client.GetAll(ctx, refs)
	require.NoError(t, err)
	return func() {
		t.Helper()
		after, err := client.GetAll(ctx, refs)
		require.NoError(t, err)
		for i, d := range after {
			require.True(t, d.Exists(), refs[i].Parent.ID)
			require.Equal(t, before[i].UpdateTime, d.UpdateTime, refs[i].Parent.ID)
		}
	}
}

func TestDeletionForeignMatchesPreserveBothCheckpoints(t *testing.T) {
	for _, field := range []string{"requestRef", "support.requestRef", "channel.channelId", "selector.target.channelID"} {
		t.Run(field, func(t *testing.T) {
			ctx := context.Background()
			adapter, a, identity := currentAdapterFixture(t)
			s := adapter.Store
			_, b, oauthID := deletionFixture(t)
			original, err := s.Acquire(ctx, b)
			require.NoError(t, err)
			receipt := s.Client.Collection("support-requests").Doc(b.Selector.RequestRef)
			doc, err := receipt.Get(ctx)
			require.NoError(t, err)
			var other SupportRequest
			require.NoError(t, doc.DataTo(&other))
			index, oauth := s.deletionIndex(other), s.Client.Collection("oauth-transactions").Doc(oauthID)
			ref, wrong, right := oauth, a.Selector.RequestRef, b.Selector.RequestRef
			switch field {
			case "requestRef":
				ref = index
			case "selector.target.channelID":
				ref = s.Client.Collection(supportDeleteExecutions).Doc(b.Selector.ExecutionRef)
				wrong, right = a.Selector.Target.ChannelID, b.Selector.Target.ChannelID
			case "channel.channelId":
				wrong, right = a.Selector.Target.ChannelID, ""
			}
			_, err = ref.Update(ctx, []firestore.Update{{Path: field, Value: wrong}})
			require.NoError(t, err)
			preserved := requireUnchangedDeletionDocs(t, s.Client, receipt, index, oauth,
				s.Client.Collection(supportDeleteExecutions).Doc(b.Selector.ExecutionRef),
				s.Client.Collection(supportDeleteClaims).Doc(b.Selector.ProofRef),
				s.Client.Collection(serviceaccess.Collection).Doc(b.Selector.Target.ChannelID),
				s.Client.Collection("support-requests").Doc(a.Selector.RequestRef),
				s.Client.Collection(supportDeleteClaims).Doc(a.Selector.ProofRef),
				s.Client.Collection(serviceaccess.Collection).Doc(a.Selector.Target.ChannelID))
			engine := supportdelete.Engine{Store: s, Effects: adapter, Clock: adapter.Clock, Manifest: a.Manifest}
			requireDeletionBlockedBeforeErasure(t, adapter, a, identity)
			_, err = s.Acquire(ctx, b)
			require.ErrorIs(t, err, supportdelete.ErrConflict)
			preserved()
			_, err = ref.Update(ctx, []firestore.Update{{Path: field, Value: right}})
			require.NoError(t, err)
			resumed, err := s.Acquire(ctx, b)
			require.NoError(t, err)
			require.Equal(t, original, resumed)
			_, err = engine.Run(ctx, a.Selector, a.OwnerRef)
			require.ErrorIs(t, err, ErrDeletionGate)
			now := a.Now.Add(time.Second)
			adapter.Clock = func() time.Time { return now }
			engine.Clock = adapter.Clock
			adapter.Gates.WritersResumedAt = now
			out, err := engine.Run(ctx, a.Selector, a.OwnerRef)
			require.NoError(t, err)
			require.Equal(t, "COMPLETED", out.Code)
			resumed, err = s.Acquire(ctx, b)
			require.NoError(t, err)
			require.Equal(t, original, resumed)
		})
	}
}

func TestDeletionOAuthPageRequiresConsistentOwnership(t *testing.T) {
	ctx := context.Background()
	verifiedID, err := opaque()
	require.NoError(t, err)
	pendingID, err := opaque()
	require.NoError(t, err)
	s, a, proof := deletionFixtureWithAttempts(t, map[string]string{verifiedID: "channel_verified", pendingID: "pending"})
	e, err := s.Acquire(ctx, a)
	require.NoError(t, err)
	e = advanceDeletion(t, s, e, 8, a.Now)
	op := supportdelete.NewOperation(e, a.Now)
	adapter := &FirestoreDeletionEffects{Store: s, RestoreGuard: deletionFixtureEffects{}, Clock: func() time.Time { return a.Now }}
	collection := s.Client.Collection("oauth-transactions")
	uid := a.Selector.Target.ChannelID
	candidate, err := collection.Doc(verifiedID).Get(ctx)
	require.NoError(t, err)
	refs := []*firestore.DocumentRef{}
	for _, data := range []any{
		OAuthTransaction{Purpose: "login", Status: "consumed", Channel: Channel{ID: uid}},
		map[string]any{"channel": Channel{ID: uid}, "status": "channel_verified"},
	} {
		id, err := opaque()
		require.NoError(t, err)
		ref := collection.Doc(id)
		_, err = ref.Set(ctx, data)
		require.NoError(t, err)
		refs = append(refs, ref)
		t.Cleanup(func() { _, _ = ref.Delete(ctx) })
	}
	refs = append(refs, candidate.Ref, collection.Doc(pendingID))
	_, other, otherID := deletionFixture(t)
	otherReceipt := s.Client.Collection("support-requests").Doc(other.Selector.RequestRef)
	_, err = otherReceipt.Update(ctx, []firestore.Update{{Path: "oauthTransactionId", Value: refs[0].ID}})
	require.NoError(t, err)
	unchanged := requireUnchangedDeletionDocs(t, s.Client, refs...)
	_, err = adapter.Apply(ctx, op)
	require.ErrorIs(t, err, supportdelete.ErrConflict)
	unchanged()
	_, err = otherReceipt.Update(ctx, []firestore.Update{{Path: "oauthTransactionId", Value: otherID}})
	require.NoError(t, err)
	for _, change := range []firestore.Update{
		{Path: "support.requestId", Value: "other"},
		{Path: "support.environment", Value: "production"},
		{Path: "support.purpose", Value: "revoke"},
		{Path: "support.requestRef", Value: other.Selector.RequestRef},
		{Path: "support", Value: firestore.Delete},
		{Path: "status", Value: "consumed"},
	} {
		_, err = refs[2].Update(ctx, []firestore.Update{change})
		require.NoError(t, err)
		unchanged = requireUnchangedDeletionDocs(t, s.Client, refs...)
		_, err = adapter.Apply(ctx, op)
		require.ErrorIs(t, err, supportdelete.ErrConflict, change.Path)
		unchanged()
		_, err = refs[2].Set(ctx, candidate.Data())
		require.NoError(t, err)
	}
	_, err = adapter.Apply(ctx, op)
	require.NoError(t, err)
	for _, ref := range refs {
		_, err = ref.Get(ctx)
		require.Equal(t, codes.NotFound, status.Code(err))
	}
	for _, id := range []string{proof, otherID} {
		_, err = collection.Doc(id).Get(ctx)
		require.NoError(t, err)
	}
}

func TestDeletionWorkMonthMustBelongToChannel(t *testing.T) {
	ctx := context.Background()
	s, start, _ := deletionFixture(t)
	e, err := s.Acquire(ctx, start)
	require.NoError(t, err)
	e = advanceDeletion(t, s, e, 6, start.Now)
	ref := s.Client.Collection(repository.WorkMonths).Doc(repository.WorkMonthID("UC"+start.Selector.ExecutionRef[:22], "2026-10"))
	_, err = ref.Set(ctx, map[string]any{"user-id": start.Selector.Target.ChannelID, "month": "2026-10"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = ref.Delete(ctx) })
	unchanged := requireUnchangedDeletionDocs(t, s.Client, ref)
	adapter := &FirestoreDeletionEffects{Store: s, RestoreGuard: deletionFixtureEffects{}, Clock: func() time.Time { return start.Now }}
	_, err = adapter.Apply(ctx, supportdelete.NewOperation(e, start.Now))
	require.ErrorIs(t, err, supportdelete.ErrConflict)
	unchanged()
}

func TestDeletionCannotConsumeOrReissueForeignChallenge(t *testing.T) {
	ctx := context.Background()
	f := newRecoveryFixture(t)
	s, start, _ := deletionFixture(t)
	challenge := s.Client.Collection("support-challenges").Doc(digest(f.challenge))
	_, err := challenge.Update(ctx, []firestore.Update{{Path: "requestRef", Value: start.Selector.RequestRef}})
	require.NoError(t, err)
	unchanged := requireUnchangedDeletionDocs(t, s.Client, challenge, f.document(t).Ref)
	_, err = f.store.Reissue(ctx, f.ref, f.now)
	require.Error(t, err)
	e, err := s.Acquire(ctx, start)
	require.NoError(t, err)
	e = advanceDeletion(t, s, e, 9, start.Now)
	adapter := &FirestoreDeletionEffects{Store: s, RestoreGuard: deletionFixtureEffects{}, Clock: func() time.Time { return start.Now }}
	_, err = adapter.Apply(ctx, supportdelete.NewOperation(e, start.Now))
	require.ErrorIs(t, err, supportdelete.ErrConflict)
	unchanged()
}

func TestDeletionFinalizeRechecksReceiptLinksWithoutRescanningNewLogins(t *testing.T) {
	ctx := context.Background()
	s, a, proof := deletionFixture(t)
	e, err := s.Acquire(ctx, a)
	require.NoError(t, err)
	e = advanceDeletion(t, s, e, len(supportdelete.Steps()), a.Now)
	_, b, otherProof := deletionFixture(t)
	other := s.Client.Collection("support-requests").Doc(b.Selector.RequestRef)
	login := s.Client.Collection("oauth-transactions").Doc(digest(proof + "new login"))
	_, err = login.Set(ctx, OAuthTransaction{Purpose: "login", Channel: Channel{ID: a.Selector.Target.ChannelID}, Status: "channel_verified"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = login.Delete(ctx) })
	keepLogin := requireUnchangedDeletionDocs(t, s.Client, login)
	_, err = other.Update(ctx, []firestore.Update{{Path: "oauthTransactionId", Value: proof}})
	require.NoError(t, err)
	unchanged := requireUnchangedDeletionDocs(t, s.Client, other, login.Parent.Doc(proof),
		s.Client.Collection(supportDeleteExecutions).Doc(a.Selector.ExecutionRef),
		s.Client.Collection(serviceaccess.Collection).Doc(a.Selector.Target.ChannelID))
	require.ErrorIs(t, s.Finalize(ctx, e, a.Now), supportdelete.ErrConflict)
	unchanged()
	_, err = other.Update(ctx, []firestore.Update{{Path: "oauthTransactionId", Value: otherProof}})
	require.NoError(t, err)
	require.NoError(t, s.Finalize(ctx, e, a.Now))
	keepLogin()
}

func TestSupportConsumeChecksChallengeOwnerForEveryPurpose(t *testing.T) {
	for _, purpose := range []SupportPurpose{SupportRevoke, SupportDisclosure, SupportDelete} {
		t.Run(string(purpose), func(t *testing.T) {
			ctx := context.Background()
			f := newRecoveryFixture(t)
			receipt := f.document(t).Ref
			_, err := receipt.Update(ctx, []firestore.Update{{Path: "purpose", Value: purpose}})
			require.NoError(t, err)
			binding, err := f.store.Resolve(ctx, f.challenge, f.now)
			require.NoError(t, err)
			auth := &FirestoreAuthStore{Client: f.store.Client}
			oauth := auth.Client.Collection("oauth-transactions").Doc(digest(f.ref + "oauth"))
			tx := OAuthTransaction{Purpose: "support", Support: &binding, Status: "channel_verified", Channel: Channel{ID: f.selector.Channel}, CreatedAt: f.now, VerifiedAt: f.now, ExpiresAt: f.now.Add(10 * time.Minute), ConfirmationRef: digest("test confirm"), PrivacyPolicyVersion: f.auth.Policy.Privacy, TermsVersion: f.auth.Policy.Terms}
			require.NoError(t, auth.CreateSupport(ctx, oauth.ID, "", tx, f.store.Environment, f.now))
			challenge := auth.Client.Collection("support-challenges").Doc(binding.ChallengeHash)
			_, err = challenge.Update(ctx, []firestore.Update{{Path: "requestRef", Value: digest("different receipt")}})
			require.NoError(t, err)
			unchanged := requireUnchangedDeletionDocs(t, auth.Client, receipt, challenge, oauth)
			consume := func() error {
				return auth.ConsumeSupport(ctx, oauth.ID, tx.ConfirmationRef, f.auth.Policy, f.store.Environment, digest(f.ref+"proof"), f.now)
			}
			require.Equal(t, "SUPPORT_CHALLENGE_INVALID", errorCode(consume()))
			unchanged()
			_, err = challenge.Update(ctx, []firestore.Update{{Path: "requestRef", Value: f.ref}})
			require.NoError(t, err)
			require.NoError(t, consume())
		})
	}
}

func createOtherDeletionReceipt(t *testing.T, s *FirestoreDeletionStore, start supportdelete.Start) []*firestore.DocumentRef {
	t.Helper()
	ctx := context.Background()
	other := &FirestoreSupportStore{Client: s.Client, Environment: start.Selector.Target.Environment}
	id := digest(start.Selector.RequestRef + "other")
	ref, challenge, err := other.Create(ctx, id, start.Selector.Target.ChannelID, SupportDelete, start.Now.Add(-time.Minute), start.Now)
	require.NoError(t, err)
	refs := []*firestore.DocumentRef{
		s.Client.Collection("support-requests").Doc(ref),
		s.Client.Collection("support-challenges").Doc(digest(challenge)),
		s.Client.Collection("support-request-ids").Doc(digest(other.Environment + ":" + id)),
	}
	t.Cleanup(func() {
		for _, ref := range refs {
			_, err := ref.Delete(ctx)
			require.NoError(t, err)
		}
	})
	return refs
}

func requireDeletionBlockedBeforeErasure(t *testing.T, adapter *CurrentDeletionEffects, start supportdelete.Start, identity *currentTestAuth, refs ...*firestore.DocumentRef) {
	t.Helper()
	ctx := context.Background()
	s := adapter.Store
	selector := start.Selector
	preserved := requireUnchangedDeletionDocs(t, s.Client, append(refs,
		s.Client.Collection("support-requests").Doc(selector.RequestRef),
		s.Client.Collection(supportDeleteClaims).Doc(selector.ProofRef),
		s.Client.Collection(serviceaccess.Collection).Doc(selector.Target.ChannelID))...)
	engine := supportdelete.Engine{Store: s, Effects: adapter, Clock: adapter.Clock, Manifest: start.Manifest}
	run := func() {
		t.Helper()
		out, err := engine.Run(ctx, selector, start.OwnerRef)
		require.ErrorIs(t, err, supportdelete.ErrConflict)
		require.Equal(t, "WORKFLOW_BLOCKED", out.Code)
		require.Zero(t, identity.deletes)
		preserved()
	}
	run()
	e, err := s.Acquire(ctx, start)
	require.NoError(t, err)
	require.Equal(t, supportdelete.Step{Action: "delete", Scope: "seat-state"}, supportdelete.Steps()[e.Cursor])
	checkpoint := requireUnchangedDeletionDocs(t, s.Client, s.Client.Collection(supportDeleteExecutions).Doc(selector.ExecutionRef))
	run()
	checkpoint()
}

func TestDeletionPreflightPreservesUnverifiedReceiptForSameChannel(t *testing.T) {
	ctx := context.Background()
	s, start, proof := deletionFixture(t)
	channel := start.Selector.Target.ChannelID
	user := s.Client.Collection(repository.USERS).Doc(channel)
	seat := s.Client.Collection(repository.SEATS).Doc(start.Selector.RequestRef)
	login := s.Client.Collection("oauth-transactions").Doc(digest(proof + "login"))
	_, err := user.Set(ctx, map[string]any{"total-study-sec": 1})
	require.NoError(t, err)
	_, err = seat.Create(ctx, map[string]any{repository.UserIDDocProperty: channel})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := seat.Delete(ctx)
		require.NoError(t, err)
	})
	_, err = login.Create(ctx, OAuthTransaction{Purpose: "login", Status: "consumed", Channel: Channel{ID: channel}})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := login.Delete(ctx)
		require.NoError(t, err)
	})
	adapter, identity := currentAdapterForStart(t, s, start)
	// 初回確保の後に作られた別受付も保全する。
	refs := createOtherDeletionReceipt(t, s, start)
	requireDeletionBlockedBeforeErasure(t, adapter, start, identity, append(refs, seat, user, login, login.Parent.Doc(proof))...)
}

func TestDeletionStartRequiresSoleReceiptForChannel(t *testing.T) {
	for _, purpose := range []SupportPurpose{SupportDisclosure, SupportRevoke, SupportDelete} {
		t.Run(string(purpose), func(t *testing.T) {
			ctx := context.Background()
			s, start, _ := deletionFixture(t)
			channel := start.Selector.Target.ChannelID
			receipts := &FirestoreSupportStore{Client: s.Client, Environment: start.Selector.Target.Environment}
			id := digest(start.Selector.RequestRef + "other")
			ref, challenge, err := receipts.Create(ctx, id, channel, purpose, start.Now.Add(-time.Hour), start.Now)
			require.NoError(t, err)
			receipt := []*firestore.DocumentRef{
				s.Client.Collection("support-requests").Doc(ref),
				s.Client.Collection("support-challenges").Doc(digest(challenge)),
				s.Client.Collection("support-request-ids").Doc(digest(receipts.Environment + ":" + id)),
			}
			// 本人確認を確定していない試行は、対象チャンネルと別受付への参照を持つ。
			binding, err := receipts.Resolve(ctx, challenge, start.Now)
			require.NoError(t, err)
			attempt := s.Client.Collection("oauth-transactions").Doc(digest(ref + "attempt"))
			require.NoError(t, (&FirestoreAuthStore{Client: s.Client}).CreateSupport(ctx, attempt.ID, "", OAuthTransaction{
				Purpose: "support", Support: &binding, Status: "channel_verified", Channel: Channel{ID: channel},
				CreatedAt: start.Now, VerifiedAt: start.Now, ExpiresAt: start.Now.Add(10 * time.Minute), ConfirmationRef: digest(ref + "confirm"),
			}, receipts.Environment, start.Now))
			remove := func(refs ...*firestore.DocumentRef) {
				t.Helper()
				for _, r := range refs {
					_, err := r.Delete(ctx)
					require.NoError(t, err)
				}
			}
			t.Cleanup(func() { remove(append(receipt, attempt)...) })
			unchanged := requireUnchangedDeletionDocs(t, s.Client, append([]*firestore.DocumentRef{attempt, s.Client.Collection("support-requests").Doc(start.Selector.RequestRef)}, receipt...)...)
			_, err = s.Acquire(ctx, start)
			require.ErrorIs(t, err, supportdelete.ErrConflict)
			unchanged()
			docs, err := s.Client.GetAll(ctx, []*firestore.DocumentRef{
				s.Client.Collection(serviceaccess.Collection).Doc(channel),
				s.Client.Collection(supportDeleteExecutions).Doc(start.Selector.ExecutionRef),
				s.Client.Collection(supportDeleteClaims).Doc(start.Selector.ProofRef),
			})
			require.NoError(t, err)
			for _, doc := range docs {
				require.False(t, doc.Exists(), doc.Ref.Parent.ID)
			}
			// 受付の文書がなくても、帰属を確かめられない試行は消去の前に保全する。
			remove(receipt...)
			adapter, identity := currentAdapterForStart(t, s, start)
			requireDeletionBlockedBeforeErasure(t, adapter, start, identity, attempt)
		})
	}
}
