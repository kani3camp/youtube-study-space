package supportdelete

import (
	"context"
	"strings"
	"time"
)

// MockSelectorは組み込みの合成テストデータを識別する。入力参照から証拠や一覧の証跡は作らない。
// 運用マニフェストは既存ケースを選ぶだけとする。
func MockSelector() Selector {
	base := strings.Repeat("0123456789abcdef", 4)
	return Selector{Target: Target{Environment: "development", ProjectID: "demo-youtube-study-space-ci", ChannelID: "UCsynthetic0000000000001"}, RequestRef: base, ExecutionRef: "1" + base[1:], ProofRef: "2" + base[1:]}
}

type mockStore struct {
	execution          Execution
	claimed, completed bool
}

func (s *mockStore) Acquire(_ context.Context, start Start) (Execution, error) {
	if start.Selector != MockSelector() {
		return Execution{}, ErrInvalid
	}
	if s.completed {
		return Execution{}, ErrCompleted
	}
	if s.claimed {
		if s.execution.Selector != start.Selector || s.execution.Manifest != start.Manifest {
			return Execution{}, ErrConflict
		}
		if s.execution.OwnerRef != start.OwnerRef {
			return Execution{}, ErrBusy
		}
		return s.execution, nil
	}
	now := start.Now.UTC().Truncate(time.Microsecond)
	s.execution = Execution{Selector: start.Selector, Manifest: start.Manifest, OwnerRef: start.OwnerRef, Revision: 1, Generation: 1, GuardSince: now, Cutoff: now, AcceptedAt: now.Add(-time.Hour), DeleteBy: now.Add(-time.Hour).Add(7 * 24 * time.Hour), UpdatedAt: now, EvidenceDigest: strings.Repeat("a", 64)}
	s.claimed = true
	return s.execution, nil
}

func (s *mockStore) Refresh(_ context.Context, e Execution, _ time.Time) (Execution, error) {
	if s.completed || e != s.execution {
		return Execution{}, ErrConflict
	}
	return e, nil
}

func (s *mockStore) Commit(_ context.Context, e Execution, v Evidence, now time.Time) (Execution, error) {
	if s.completed || e != s.execution || e.Cursor >= len(Steps()) || v.Validate(NewOperation(e, e.UpdatedAt), now) != nil {
		return Execution{}, ErrConflict
	}
	e.Cursor++
	e.Revision++
	e.EvidenceDigest = EvidenceDigest(e.EvidenceDigest, v)
	e.UpdatedAt = now
	s.execution = e
	return e, nil
}

func (s *mockStore) Restart(_ context.Context, e Execution, now time.Time) (Execution, error) {
	if s.completed || e != s.execution {
		return Execution{}, ErrConflict
	}
	e.Cursor, e.UpdatedAt, e.RemainingSince = 0, now, now
	e.Revision++
	s.execution = e
	return e, nil
}

func (s *mockStore) Reinspect(_ context.Context, e Execution, now time.Time) (Execution, error) {
	if s.completed || e != s.execution {
		return Execution{}, ErrConflict
	}
	e.Cursor, e.UpdatedAt = InspectionStart(), now
	e.Revision++
	s.execution = e
	return e, nil
}

func (s *mockStore) Finalize(_ context.Context, e Execution, _ time.Time) error {
	if s.completed {
		return ErrCompleted
	}
	if e != s.execution || e.Cursor != len(Steps()) {
		return ErrConflict
	}
	s.completed = true
	return nil
}

func (s *mockStore) Recover(_ context.Context, v Recovery, now time.Time) error {
	e := s.execution
	if s.completed || !s.claimed {
		return ErrConflict
	}
	if !v.Stopped || !ValidRef(v.TraceRef) || !ValidRef(v.NewOwnerRef) || v.NewOwnerRef == v.PreviousOwnerRef || v.Selector != e.Selector || v.PreviousOwnerRef != e.OwnerRef || v.Revision != e.Revision || v.Generation != e.Generation || v.ManifestRef != e.Manifest.Ref || v.ObservedAt.Before(now.Add(-time.Minute)) || v.ObservedAt.After(now) || now.Before(e.UpdatedAt) || v.ObservedAt.Before(e.UpdatedAt) {
		return ErrEvidence
	}
	s.execution.OwnerRef = v.NewOwnerRef
	s.execution.Revision++
	return nil
}
