//go:build integration

package mypage

import (
	"context"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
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
			require.Equal(t, found.UpdatedAt, found.RemainingSince)
			require.True(t, found.RemainingSince.After(before.UpdatedAt))
			require.True(t, remains(), "the run that finds it must not erase it")
			// 期限・対象・所有者・世代は変えない。
			kept := before
			kept.Cursor, kept.Revision, kept.UpdatedAt, kept.EvidenceDigest = found.Cursor, found.Revision, found.UpdatedAt, found.EvidenceDigest
			kept.RemainingSince = found.RemainingSince
			require.Equal(t, kept, found)

			// 検出より前の確認のままでは進まない。
			blocked, err := f.run(t)
			require.ErrorIs(t, err, ErrDeletionGate)
			require.Equal(t, found, blocked)
			require.True(t, remains())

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

// 書き戻しを検出して最初のステップへ戻った状態。消去済みの座席を1件だけ書き戻している。
func restartedFixture(t *testing.T) (*restartFixture, supportdelete.Execution) {
	t.Helper()
	f, _ := erasedFixture(t)
	f.rewrite(t, repository.SEATS)
	found, err := f.run(t)
	require.ErrorIs(t, err, supportdelete.ErrRemaining)
	require.Zero(t, found.Cursor)
	return f, found
}

func (f *restartFixture) rewrite(t *testing.T, collection string) *firestore.DocumentRef {
	t.Helper()
	uid := f.start.Selector.Target.ChannelID
	ref := f.Store.Client.Collection(collection).Doc("rewritten-" + uid)
	_, err := ref.Set(context.Background(), map[string]any{repository.UserIDDocProperty: uid})
	require.NoError(t, err)
	t.Cleanup(func() { _, err := ref.Delete(context.Background()); require.NoError(t, err) })
	return ref
}

// 検出の前か同時の確認、欠けた確認では、戻った直後・途中・完了の直前のどこからも進めない。
func TestDeletionRequiresConfirmationsAfterDetectionUntilCompletion(t *testing.T) {
	ctx := context.Background()
	f, found := restartedFixture(t)
	detected := found.UpdatedAt
	changes := map[string]func(){}
	for name, at := range map[string]time.Time{"before": detected.Add(-time.Microsecond), "same": detected} {
		changes["writers-"+name] = func() { f.Gates.WritersStoppedAt = at }
		changes["cache-"+name] = func() { f.Gates.CachePurgedAt = at }
		changes["restore-"+name] = func() { f.Gates.RestoreExcludedAt = at }
	}
	for _, scope := range []string{"legacy-mappings", "backups-exports", "derived-vendor", "platform-logs"} {
		edit := func(change func(*DeletionGateRecord)) func() {
			return func() {
				record := f.Gates.Manual[scope]
				change(&record)
				f.Gates.Manual[scope] = record
			}
		}
		changes[scope+"-missing"] = func() { delete(f.Gates.Manual, scope) }
		changes[scope+"-unknown"] = edit(func(r *DeletionGateRecord) { r.Status = "unknown" })
		changes[scope+"-unreferenced"] = edit(func(r *DeletionGateRecord) { r.EvidenceRef = "" })
		changes[scope+"-before"] = edit(func(r *DeletionGateRecord) { r.ObservedAt = detected.Add(-time.Microsecond) })
		changes[scope+"-same"] = edit(func(r *DeletionGateRecord) { r.ObservedAt = detected })
		changes[scope+"-future"] = edit(func(r *DeletionGateRecord) { r.ObservedAt = f.now.Add(time.Minute) })
	}
	complete := func() {
		f.Gates.Manual = map[string]DeletionGateRecord{}
		for _, scope := range []string{"legacy-mappings", "backups-exports", "derived-vendor", "platform-logs"} {
			f.Gates.Manual[scope] = DeletionGateRecord{Status: "absent", EvidenceRef: digest(scope)}
		}
		f.reconfirm()
	}
	for _, stage := range []string{"restarted", "one-step-committed", "before-completion"} {
		complete()
		current, err := f.Store.Acquire(ctx, f.start)
		require.NoError(t, err)
		switch stage {
		case "one-step-committed":
			v, err := f.Apply(ctx, supportdelete.NewOperation(current, f.Clock()))
			require.NoError(t, err)
			current, err = f.Store.Commit(ctx, current, v, f.Clock())
			require.NoError(t, err)
			require.Equal(t, 1, current.Cursor)
		case "before-completion":
			current, err = f.run(t)
			require.ErrorIs(t, err, ErrDeletionGate)
			require.Equal(t, supportdelete.ResumeStart(), current.Cursor)
			f.Gates.WritersResumedAt = f.Clock()
		}
		resumed := f.Gates.WritersResumedAt
		for name, change := range changes {
			complete()
			f.Gates.WritersResumedAt = resumed
			change()
			_, err := f.engine.Run(ctx, f.start.Selector, f.start.OwnerRef)
			assert.ErrorIs(t, err, ErrDeletionGate, stage+"/"+name)
			after, err := f.Store.Acquire(ctx, f.start)
			require.NoError(t, err, stage+"/"+name)
			assert.Equal(t, current, after, stage+"/"+name)
		}
	}
	complete()
	f.Gates.WritersResumedAt = f.Clock()
	_, err := f.engine.Run(ctx, f.start.Selector, f.start.OwnerRef)
	require.NoError(t, err)
}

// 検出の直後に落ちて、巻き戻しを保存できなかった場合を作る。
type lostRestartStore struct {
	supportdelete.Store
	lost bool
}

func (s *lostRestartStore) Restart(ctx context.Context, e supportdelete.Execution, now time.Time) (supportdelete.Execution, error) {
	if !s.lost {
		s.lost = true
		return supportdelete.Execution{}, context.DeadlineExceeded
	}
	return s.Store.Restart(ctx, e, now)
}

func TestDeletionInspectsEveryStoreAgainAfterInterruptedDetection(t *testing.T) {
	ctx := context.Background()
	f, e := erasedFixture(t)
	// 座席の確認が済んだ後に、座席と作業の記録が書き戻される。
	v, err := f.Apply(ctx, supportdelete.NewOperation(e, f.Clock()))
	require.NoError(t, err)
	_, err = f.Store.Commit(ctx, e, v, f.Clock())
	require.NoError(t, err)
	seat := f.rewrite(t, repository.SEATS)
	activity := f.rewrite(t, repository.UserActivities)
	lossy := &lostRestartStore{Store: f.Store}
	f.engine.Store = lossy
	_, err = f.run(t)
	require.ErrorIs(t, err, supportdelete.ErrRemaining)
	require.True(t, lossy.lost)
	// 検出した作業の記録だけが、次の実行までになくなる。
	_, err = activity.Delete(ctx)
	require.NoError(t, err)
	found, err := f.run(t)
	require.ErrorIs(t, err, supportdelete.ErrRemaining, "the seat must not be skipped")
	require.Zero(t, found.Cursor)
	_, err = seat.Get(ctx)
	require.NoError(t, err)
}

// 戻った後に Auth の照合記録を失うと、作り直された利用者を見分けられない。
func TestDeletionNeverRecapturesAuthUserAfterRestart(t *testing.T) {
	ctx := context.Background()
	f, found := restartedFixture(t)
	target := f.Store.Client.Collection(currentAuthTargets).Doc(f.start.Selector.ExecutionRef)
	_, err := target.Delete(ctx)
	require.NoError(t, err)
	f.identity.missing = false
	f.identity.created++
	revokes, deletes := f.identity.revokes, f.identity.deletes
	f.reconfirm()
	after, err := f.run(t)
	require.ErrorIs(t, err, supportdelete.ErrConflict)
	require.Equal(t, found, after)
	require.Equal(t, revokes, f.identity.revokes)
	require.Equal(t, deletes, f.identity.deletes)
	_, err = target.Get(ctx)
	require.Equal(t, codes.NotFound, status.Code(err))
	control, err := (&serviceaccess.FirestoreStore{Client: f.Store.Client}).Read(ctx, f.start.Selector.Target.ChannelID)
	require.NoError(t, err)
	require.True(t, control.Control.PrivacyDeletion.Active)
}

// 成功済みのジョブは操作 ID で照合して使い回すため、消し直しでも同じ ID を渡し、行が残れば止まる。
type rowsBQ struct {
	deletes []string
	rows    bool
}

func (b *rowsBQ) ApplyChannelDeletion(_ context.Context, _, operation string, inspect bool) error {
	if !inspect {
		b.deletes = append(b.deletes, operation)
	}
	if b.rows {
		return assert.AnError
	}
	return nil
}

func TestDeletionRestartKeepsBigQueryOperationAndStopsOnRemainingRows(t *testing.T) {
	f, _ := restartedFixture(t)
	bq := &rowsBQ{rows: true}
	f.BigQuery = bq
	f.reconfirm()
	for range 2 {
		e, err := f.run(t)
		require.ErrorIs(t, err, assert.AnError)
		require.Equal(t, supportdelete.Step{Action: "delete", Scope: "bigquery"}, supportdelete.Steps()[e.Cursor])
	}
	first := supportdelete.Execution{Selector: f.start.Selector}
	for supportdelete.Steps()[first.Cursor] != (supportdelete.Step{Action: "delete", Scope: "bigquery"}) {
		first.Cursor++
	}
	want := supportdelete.NewOperation(first, f.now).ID
	require.Equal(t, []string{want, want}, bq.deletes)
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

	for _, cursor := range []int{0, supportdelete.InspectionStart() - 1, supportdelete.ResumeStart(), len(supportdelete.Steps())} {
		_, err = s.Restart(ctx, at(cursor), start.Now)
		require.ErrorIs(t, err, supportdelete.ErrInvalid)
		_, err = s.Reinspect(ctx, at(cursor), start.Now)
		require.ErrorIs(t, err, supportdelete.ErrInvalid)
	}
	inspecting := at(supportdelete.InspectionStart())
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
	doc, err := execution.Get(ctx)
	require.NoError(t, err)
	require.NotContains(t, doc.Data(), "remainingSince", "executions without a detection keep the previous format")
	// 保存の精度より細かい検出時刻は切り上げる。
	restarted, err := s.Restart(ctx, inspecting, start.Now.Add(time.Nanosecond))
	require.NoError(t, err)
	require.Zero(t, restarted.Cursor)
	require.Equal(t, start.Now.Add(time.Microsecond), restarted.RemainingSince)
	stored, err = s.Acquire(ctx, start)
	require.NoError(t, err)
	require.Equal(t, restarted, stored)
	_, err = s.Restart(ctx, inspecting, start.Now)
	require.ErrorIs(t, err, supportdelete.ErrConflict, "a lost acknowledgement cannot rewind twice")
}
