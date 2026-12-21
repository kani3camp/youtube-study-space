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
	for _, field := range []string{"requestRef", "support.requestRef", "channel.channelId"} {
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
			ref, wrong, right, scope := oauth, a.Selector.RequestRef, b.Selector.RequestRef, "firestore-oauth"
			switch field {
			case "requestRef":
				ref, scope = index, "firestore-support-relations"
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
			out, err := engine.Run(ctx, a.Selector, a.OwnerRef)
			require.ErrorIs(t, err, supportdelete.ErrConflict)
			require.Equal(t, "WORKFLOW_BLOCKED", out.Code)
			e, err := s.Acquire(ctx, a)
			require.NoError(t, err)
			require.Equal(t, scope, supportdelete.Steps()[e.Cursor].Scope)
			require.Equal(t, "delete", supportdelete.Steps()[e.Cursor].Action)
			checkpoint := requireUnchangedDeletionDocs(t, s.Client, s.Client.Collection(supportDeleteExecutions).Doc(a.Selector.ExecutionRef))
			_, err = engine.Run(ctx, a.Selector, a.OwnerRef)
			require.ErrorIs(t, err, supportdelete.ErrConflict)
			require.Zero(t, identity.deletes)
			_, err = s.Acquire(ctx, b)
			require.ErrorIs(t, err, supportdelete.ErrConflict)
			preserved()
			checkpoint()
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
			out, err = engine.Run(ctx, a.Selector, a.OwnerRef)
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
	s, a, proof := deletionFixture(t)
	e, err := s.Acquire(ctx, a)
	require.NoError(t, err)
	e = advanceDeletion(t, s, e, 8, a.Now)
	op := supportdelete.NewOperation(e, a.Now)
	adapter := &FirestoreDeletionEffects{Store: s, RestoreGuard: deletionFixtureEffects{}, Clock: func() time.Time { return a.Now }}
	doc, err := s.Client.Collection("support-requests").Doc(a.Selector.RequestRef).Get(ctx)
	require.NoError(t, err)
	var receipt SupportRequest
	err = doc.DataTo(&receipt)
	require.NoError(t, err)
	collection := s.Client.Collection("oauth-transactions")
	uid := a.Selector.Target.ChannelID
	binding := SupportBinding{RequestRef: a.Selector.RequestRef, RequestID: receipt.RequestID, Purpose: receipt.Purpose, Environment: receipt.Environment, ChallengeHash: digest("old challenge")}
	candidate := OAuthTransaction{Purpose: "support", Support: &binding, Channel: Channel{ID: uid}, Status: "channel_verified"}
	refs := []*firestore.DocumentRef{}
	for _, data := range []any{
		OAuthTransaction{Purpose: "login", Status: "consumed", Channel: Channel{ID: uid}},
		map[string]any{"channel": Channel{ID: uid}, "status": "channel_verified"},
		candidate,
		OAuthTransaction{Purpose: "support", Support: &binding, Status: "pending"},
	} {
		id, err := opaque()
		require.NoError(t, err)
		ref := collection.Doc(id)
		_, err = ref.Set(ctx, data)
		require.NoError(t, err)
		refs = append(refs, ref)
		t.Cleanup(func() { _, _ = ref.Delete(ctx) })
	}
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
		_, err = refs[2].Set(ctx, candidate)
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
