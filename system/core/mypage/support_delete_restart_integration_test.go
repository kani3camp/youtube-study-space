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

type restartFixture struct {
	*CurrentDeletionEffects
	start    supportdelete.Start
	identity *currentTestAuth
	engine   *supportdelete.Engine
	now      time.Time
}

// 消去の段階を終え、不存在の確認を始める直前まで進める。
func erasedFixture(t *testing.T) (*restartFixture, supportdelete.Execution) {
	t.Helper()
	ctx := context.Background()
	a, start, identity := currentAdapterFixture(t)
	f := &restartFixture{CurrentDeletionEffects: a, start: start, identity: identity, now: start.Now}
	a.Clock = func() time.Time { f.now = f.now.Add(time.Microsecond); return f.now }
	f.engine = &supportdelete.Engine{Store: a.Store, Effects: a, Manifest: start.Manifest, Clock: a.Clock}
	e, err := a.Store.Acquire(ctx, start)
	require.NoError(t, err)
	for e.Cursor < supportdelete.InspectionStart() {
		v, err := a.Apply(ctx, supportdelete.NewOperation(e, a.Clock()))
		require.NoError(t, err)
		e, err = a.Store.Commit(ctx, e, v, a.Clock())
		require.NoError(t, err)
	}
	return f, e
}

func (f *restartFixture) run(t *testing.T) (supportdelete.Execution, error) {
	t.Helper()
	_, runErr := f.engine.Run(context.Background(), f.start.Selector, f.start.OwnerRef)
	e, err := f.Store.Acquire(context.Background(), f.start)
	require.NoError(t, err)
	return e, runErr
}

func (f *restartFixture) reconfirm() {
	now := f.Clock()
	f.Gates.ExpiresAt = now.Add(30 * time.Minute)
	f.Gates.WritersStoppedAt, f.Gates.CachePurgedAt, f.Gates.RestoreExcludedAt = now, now, now
	for scope, record := range f.Gates.Manual {
		record.ObservedAt = now
		f.Gates.Manual[scope] = record
	}
}

func TestDeletionErasesRewrittenDataOnlyAfterStopsAreReconfirmed(t *testing.T) {
	for _, tc := range []struct{ scope, collection string }{
		{"seat-state", repository.SEATS},
		{"firestore-primary", repository.UserActivities},
		{"firestore-web", "web-accounts"},
		{"firebase-auth", ""},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			ctx := context.Background()
			f, before := erasedFixture(t)
			uid := f.start.Selector.Target.ChannelID
			id := "rewritten-" + uid
			if tc.collection == "web-accounts" {
				id = uid
			}
			remains := func() bool { return !f.identity.missing }
			if tc.collection == "" {
				f.identity.missing = false
			} else {
				rewritten := f.Store.Client.Collection(tc.collection).Doc(id)
				bystander := f.Store.Client.Collection(tc.collection).Doc("bystander-" + uid)
				_, err := rewritten.Set(ctx, map[string]any{repository.UserIDDocProperty: uid})
				require.NoError(t, err)
				_, err = bystander.Set(ctx, map[string]any{repository.UserIDDocProperty: "UCother000000000000000001"})
				require.NoError(t, err)
				t.Cleanup(func() {
					_, err := bystander.Get(ctx)
					require.NoError(t, err, "another channel's record must survive")
					_, err = bystander.Delete(ctx)
					require.NoError(t, err)
					_, err = rewritten.Delete(ctx)
					require.NoError(t, err)
				})
				remains = func() bool {
					_, err := rewritten.Get(ctx)
					if err != nil {
						require.Equal(t, codes.NotFound, status.Code(err))
					}
					return err == nil
				}
			}

			found, err := f.run(t)
			require.ErrorIs(t, err, supportdelete.ErrRemaining)
			require.Zero(t, found.Cursor)
			require.True(t, found.UpdatedAt.After(before.UpdatedAt))
			require.True(t, remains(), "the run that finds it must not erase it")
			// 期限・対象・所有者・世代は変えない。
			kept := before
			kept.Cursor, kept.Revision, kept.UpdatedAt, kept.EvidenceDigest = found.Cursor, found.Revision, found.UpdatedAt, found.EvidenceDigest
			require.Equal(t, kept, found)

			// 検出より前の確認では、有効期間内でも、1つでも古ければ進まない。
			stale := f.Gates
			manual := stale.Manual["platform-logs"]
			for _, age := range []func(){
				func() { f.Gates.WritersStoppedAt = stale.WritersStoppedAt },
				func() { f.Gates.CachePurgedAt = stale.CachePurgedAt },
				func() { f.Gates.RestoreExcludedAt = stale.RestoreExcludedAt },
				func() { f.Gates.Manual["platform-logs"] = manual },
			} {
				f.reconfirm()
				age()
				blocked, err := f.run(t)
				require.ErrorIs(t, err, ErrDeletionGate)
				require.Equal(t, found, blocked)
				require.True(t, remains())
			}

			f.reconfirm()
			stopped, err := f.run(t)
			require.ErrorIs(t, err, ErrDeletionGate, "erasure and inspection finish, then wait for writer resumption")
			require.Equal(t, supportdelete.ResumeStart(), stopped.Cursor)
			require.False(t, remains())
			control, err := (&serviceaccess.FirestoreStore{Client: f.Store.Client}).Read(ctx, uid)
			require.NoError(t, err)
			require.True(t, control.Control.PrivacyDeletion.Active)

			f.Gates.WritersResumedAt = f.Clock()
			_, err = f.engine.Run(ctx, f.start.Selector, f.start.OwnerRef)
			require.NoError(t, err)
			_, err = f.Store.Acquire(ctx, f.start)
			require.ErrorIs(t, err, supportdelete.ErrCompleted)
		})
	}
}

// BigQuery の残りと、読み取りの失敗では戻さない。
func TestDeletionInspectionFailureWithoutFirestoreOrAuthTargetDoesNotRestart(t *testing.T) {
	f, _ := erasedFixture(t)
	f.BigQuery.(*currentTestBQ).err = context.DeadlineExceeded
	for range 2 {
		e, err := f.run(t)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, supportdelete.Step{Action: "inspect", Scope: "bigquery"}, supportdelete.Steps()[e.Cursor])
	}
}

func TestDeletionRestartIsFencedAndLimitedToInspection(t *testing.T) {
	ctx := context.Background()
	s, start, _ := deletionFixture(t)
	start.Manifest.Mode = "live"
	e, err := s.Acquire(ctx, start)
	require.NoError(t, err)
	execution := s.Client.Collection(supportDeleteExecutions).Doc(e.Selector.ExecutionRef)
	at := func(cursor int) supportdelete.Execution {
		t.Helper()
		_, err := execution.Update(ctx, []firestore.Update{{Path: "cursor", Value: cursor}})
		require.NoError(t, err)
		moved := e
		moved.Cursor = cursor
		return moved
	}
	target := s.Client.Collection(currentAuthTargets).Doc(e.Selector.ExecutionRef)
	inspecting := at(supportdelete.InspectionStart())
	_, err = s.Restart(ctx, inspecting, start.Now)
	require.ErrorIs(t, err, supportdelete.ErrUnavailable, "a lost Auth record must not adopt a recreated user")
	_, err = target.Set(ctx, map[string]any{"createdAtMillis": int64(1), "inspected": false})
	require.NoError(t, err)

	for _, cursor := range []int{0, supportdelete.InspectionStart() - 1, supportdelete.ResumeStart(), len(supportdelete.Steps())} {
		_, err = s.Restart(ctx, at(cursor), start.Now)
		require.ErrorIs(t, err, supportdelete.ErrInvalid)
	}
	inspecting = at(supportdelete.InspectionStart())
	for _, change := range []func(*supportdelete.Execution){
		func(e *supportdelete.Execution) { e.OwnerRef = digest("other-owner") },
		func(e *supportdelete.Execution) { e.Revision++ },
		func(e *supportdelete.Execution) { e.Generation++ },
	} {
		stale := inspecting
		change(&stale)
		_, err = s.Restart(ctx, stale, start.Now)
		require.ErrorIs(t, err, supportdelete.ErrConflict)
	}
	stored, err := s.Acquire(ctx, start)
	require.NoError(t, err)
	require.Equal(t, inspecting, stored)
	restarted, err := s.Restart(ctx, inspecting, start.Now)
	require.NoError(t, err)
	require.Zero(t, restarted.Cursor)
	_, err = s.Restart(ctx, inspecting, start.Now)
	require.ErrorIs(t, err, supportdelete.ErrConflict, "a lost acknowledgement cannot rewind twice")
}
