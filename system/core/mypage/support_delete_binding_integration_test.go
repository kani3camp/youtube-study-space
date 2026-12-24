//go:build integration

package mypage

import (
	"context"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/require"

	"app.modules/core/serviceaccess"
	"app.modules/core/supportdelete"
)

func TestDeletionFinalizePreservesBothRequestsWhenBindingChanges(t *testing.T) {
	for _, changed := range []string{"request-id", "oauth-id", "index-owner", "index-missing", "oauth-owner", "verification-binding", "verification-missing", "verification-null", "verification-replaced"} {
		t.Run(changed, func(t *testing.T) {
			ctx := context.Background()
			s, start, oauthID := deletionFixture(t)
			e, err := s.Acquire(ctx, start)
			require.NoError(t, err)
			e = advanceDeletion(t, s, e, len(supportdelete.Steps()), start.Now)
			_, other, otherOAuthID := deletionFixture(t)
			receipt := s.Client.Collection("support-requests").Doc(e.Selector.RequestRef)
			otherReceipt := receipt.Parent.Doc(other.Selector.RequestRef)
			first, err := receipt.Get(ctx)
			require.NoError(t, err)
			second, err := otherReceipt.Get(ctx)
			require.NoError(t, err)
			indexes := s.Client.Collection("support-request-ids")
			index := indexes.Doc(digest("development:" + first.Data()["requestId"].(string)))
			otherIndex := indexes.Doc(digest("development:" + second.Data()["requestId"].(string)))
			oauth := s.Client.Collection("oauth-transactions").Doc(oauthID)
			otherOAuth := oauth.Parent.Doc(otherOAuthID)
			switch changed {
			case "request-id":
				_, err = receipt.Update(ctx, []firestore.Update{{Path: "requestId", Value: second.Data()["requestId"]}})
			case "oauth-id":
				_, err = receipt.Update(ctx, []firestore.Update{{Path: "oauthTransactionId", Value: otherOAuthID}})
			case "index-owner":
				_, err = index.Update(ctx, []firestore.Update{{Path: "requestRef", Value: other.Selector.RequestRef}})
			case "index-missing":
				_, err = index.Delete(ctx)
			case "oauth-owner":
				otherProof, readErr := otherOAuth.Get(ctx)
				require.NoError(t, readErr)
				_, err = oauth.Set(ctx, otherProof.Data())
			case "verification-binding":
				_, err = receipt.Update(ctx, []firestore.Update{{Path: "deleteVerification.binding", Value: digest("synthetic-different-proof")}})
			case "verification-missing":
				_, err = receipt.Update(ctx, []firestore.Update{{Path: "deleteVerification", Value: firestore.Delete}})
			case "verification-null":
				_, err = receipt.Update(ctx, []firestore.Update{{Path: "deleteVerification", Value: nil}})
			case "verification-replaced":
				// A self-consistent verification still has to match the one held at Acquire.
				_, err = oauth.Delete(ctx)
				require.NoError(t, err)
				var replacement SupportRequest
				require.NoError(t, first.DataTo(&replacement))
				replacement.DeleteVerification.OAuthVerifiedAt = replacement.DeleteVerification.OAuthVerifiedAt.Add(time.Second)
				replacement.DeleteVerification.Binding = replacement.DeleteVerification.bindingFor(e.Selector.RequestRef, replacement)
				_, err = receipt.Set(ctx, replacement)
			}
			require.NoError(t, err)
			exec := s.Client.Collection(supportDeleteExecutions).Doc(e.Selector.ExecutionRef)
			claim := s.Client.Collection(supportDeleteClaims).Doc(e.Selector.ProofRef)
			refs := []*firestore.DocumentRef{receipt, otherReceipt, otherIndex, otherOAuth, claim, exec}
			if changed != "index-missing" {
				refs = append(refs, index)
			}
			if changed != "verification-replaced" {
				refs = append(refs, oauth)
			}
			before, err := s.Client.GetAll(ctx, refs)
			require.NoError(t, err)
			_, err = s.Acquire(ctx, start)
			require.ErrorIs(t, err, supportdelete.ErrConflict)
			require.ErrorIs(t, s.Finalize(ctx, e, start.Now), supportdelete.ErrConflict)
			after, err := s.Client.GetAll(ctx, refs)
			require.NoError(t, err)
			for i, doc := range after {
				require.True(t, doc.Exists())
				require.Equal(t, before[i].UpdateTime, doc.UpdateTime)
			}
			control, err := (&serviceaccess.FirestoreStore{Client: s.Client}).Read(ctx, e.Selector.Target.ChannelID)
			require.NoError(t, err)
			require.True(t, control.Control.PrivacyDeletion.Active)
		})
	}
}

func TestDeletionClaimMustMatchBeforeSideEffectsAndRecovery(t *testing.T) {
	for _, changed := range []string{"missing", "wrong-execution", "wrong-request", "malformed"} {
		t.Run(changed, func(t *testing.T) {
			ctx := context.Background()
			a, start, auth := currentAdapterFixture(t)
			s := a.Store
			e, err := s.Acquire(ctx, start)
			require.NoError(t, err)
			claim := s.Client.Collection(supportDeleteClaims).Doc(e.Selector.ProofRef)
			switch changed {
			case "missing":
				_, err = claim.Delete(ctx)
			case "wrong-execution":
				_, err = claim.Update(ctx, []firestore.Update{{Path: "executionRef", Value: digest("another-execution")}})
			case "wrong-request":
				_, err = claim.Update(ctx, []firestore.Update{{Path: "requestRef", Value: digest("another-request")}})
			case "malformed":
				_, err = claim.Update(ctx, []firestore.Update{{Path: "requestRef", Value: false}})
			}
			require.NoError(t, err)

			exec := s.Client.Collection(supportDeleteExecutions).Doc(e.Selector.ExecutionRef)
			before, err := exec.Get(ctx)
			require.NoError(t, err)
			_, err = s.Acquire(ctx, start)
			require.ErrorIs(t, err, supportdelete.ErrConflict)
			_, err = s.Refresh(ctx, e, start.Now)
			require.ErrorIs(t, err, supportdelete.ErrConflict)
			op := supportdelete.NewOperation(e, start.Now)
			_, err = a.Apply(ctx, op)
			require.ErrorIs(t, err, supportdelete.ErrConflict)
			require.Zero(t, auth.revokes)
			require.Zero(t, auth.deletes)
			ev, err := (deletionFixtureEffects{}).Apply(ctx, op)
			require.NoError(t, err)
			_, err = s.Commit(ctx, e, ev, start.Now)
			require.ErrorIs(t, err, supportdelete.ErrConflict)
			require.ErrorIs(t, s.Recover(ctx, stoppedDeletionRecovery(e, start.Now), start.Now), supportdelete.ErrConflict)
			after, err := exec.Get(ctx)
			require.NoError(t, err)
			require.Equal(t, before.UpdateTime, after.UpdateTime)
			control, err := (&serviceaccess.FirestoreStore{Client: s.Client}).Read(ctx, e.Selector.Target.ChannelID)
			require.NoError(t, err)
			require.True(t, control.Control.PrivacyDeletion.Active)
		})
	}
}

func TestDeletionCompletedCheckpointRequiresClaim(t *testing.T) {
	ctx := context.Background()
	s, start, _ := deletionFixture(t)
	e, err := s.Acquire(ctx, start)
	require.NoError(t, err)
	e = advanceDeletion(t, s, e, len(supportdelete.Steps()), start.Now)
	_, err = s.Client.Collection(supportDeleteClaims).Doc(e.Selector.ProofRef).Delete(ctx)
	require.NoError(t, err)
	require.ErrorIs(t, s.Finalize(ctx, e, start.Now), supportdelete.ErrConflict)
	control, err := (&serviceaccess.FirestoreStore{Client: s.Client}).Read(ctx, e.Selector.Target.ChannelID)
	require.NoError(t, err)
	require.True(t, control.Control.PrivacyDeletion.Active)
}

func TestDeletionOldCheckpointCannotDeriveBindingFromCurrentReceipt(t *testing.T) {
	ctx := context.Background()
	s, start, _ := deletionFixture(t)
	e, err := s.Acquire(ctx, start)
	require.NoError(t, err)
	exec := s.Client.Collection(supportDeleteExecutions).Doc(e.Selector.ExecutionRef)
	_, err = exec.Update(ctx, []firestore.Update{{Path: "receiptBinding", Value: firestore.Delete}})
	require.NoError(t, err)
	before, err := exec.Get(ctx)
	require.NoError(t, err)

	_, err = s.Acquire(ctx, start)
	require.ErrorIs(t, err, supportdelete.ErrUnavailable)
	_, err = s.Refresh(ctx, e, start.Now)
	require.ErrorIs(t, err, supportdelete.ErrUnavailable)
	require.ErrorIs(t, s.Recover(ctx, stoppedDeletionRecovery(e, start.Now), start.Now), supportdelete.ErrUnavailable)
	after, err := exec.Get(ctx)
	require.NoError(t, err)
	require.Equal(t, before.UpdateTime, after.UpdateTime)
	control, err := (&serviceaccess.FirestoreStore{Client: s.Client}).Read(ctx, e.Selector.Target.ChannelID)
	require.NoError(t, err)
	require.True(t, control.Control.PrivacyDeletion.Active)
}

func stoppedDeletionRecovery(e supportdelete.Execution, now time.Time) supportdelete.Recovery {
	return supportdelete.Recovery{
		Selector: e.Selector, PreviousOwnerRef: e.OwnerRef, NewOwnerRef: digest("synthetic-recovery-owner"),
		ManifestRef: e.Manifest.Ref, TraceRef: digest("synthetic-stopped-trace"), Revision: e.Revision,
		Generation: e.Generation, ObservedAt: now, Stopped: true,
	}
}
