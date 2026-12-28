//go:build integration

package mypage

import (
	"context"
	"slices"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/supportdelete"
)

// 後始末の印は文書IDがチャンネルIDなので、残ると削除した本人のIDが残る。
func TestDeletionErasesLinkRemovalMarkOfTargetOnly(t *testing.T) {
	s, start, _ := deletionFixture(t)
	ctx := context.Background()
	e, err := s.Acquire(ctx, start)
	require.NoError(t, err)
	mark := func(channel string) *firestore.DocumentRef {
		ref := s.Client.Collection(linkRemovals).Doc(channel)
		_, err := ref.Set(ctx, linkRemoval{RemovedAt: start.Now})
		require.NoError(t, err)
		t.Cleanup(func() { _, err := ref.Delete(context.Background()); require.NoError(t, err) })
		return ref
	}
	target, other := mark(start.Selector.Target.ChannelID), mark("UCsynthetic0000000000002")
	adapter := &FirestoreDeletionEffects{Store: s, RestoreGuard: deletionFixtureEffects{}, Clock: func() time.Time { return start.Now }}

	at := func(action string) supportdelete.Operation {
		cursor := slices.Index(supportdelete.Steps(), supportdelete.Step{Action: action, Scope: "firestore-web"})
		require.GreaterOrEqual(t, cursor, 0)
		e = advanceDeletion(t, s, e, cursor, start.Now)
		return supportdelete.NewOperation(e, start.Now)
	}

	op := at("delete")
	evidence, err := adapter.Apply(ctx, op)
	require.NoError(t, err)
	require.NoError(t, evidence.Validate(op, start.Now))
	_, err = target.Get(ctx)
	require.Equal(t, codes.NotFound, status.Code(err))
	_, err = other.Get(ctx)
	require.NoError(t, err, "ほかのチャンネルの印は残す")

	op = at("inspect")
	_, err = adapter.Apply(ctx, op)
	require.NoError(t, err)
	mark(start.Selector.Target.ChannelID)
	_, err = adapter.Apply(ctx, op)
	require.ErrorIs(t, err, supportdelete.ErrEvidence, "印が残っていれば検査を通さない")
}
