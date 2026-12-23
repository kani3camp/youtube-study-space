//go:build integration

package mypage

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	"app.modules/core/repository"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/require"
)

func snapshotFixture(t *testing.T) (*FirestoreSnapshotReader, string) {
	t.Helper()
	_, store, _, _, _ := authTestService(t)
	uid, err := opaque()
	if err != nil {
		t.Fatal(err)
	}
	reader := &FirestoreSnapshotReader{Client: store.Client}
	return reader, uid
}

func TestSnapshotMalformedWorkSegmentIsUnavailable(t *testing.T) {
	r, uid := snapshotFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	userRef := r.Client.Collection("users").Doc(uid)
	segmentRef := r.Client.Collection("work-segments").Doc(uid)
	_, err := userRef.Set(ctx, repository.UserDoc{TotalStudySec: 600})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := userRef.Delete(context.Background())
		require.NoError(t, err)
		_, err = segmentRef.Delete(context.Background())
		require.NoError(t, err)
	})
	_, err = segmentRef.Set(ctx, map[string]any{
		"user-id": uid, "segment-type": repository.WorkState,
		"started-at": now.Add(-2 * time.Minute), "ended-at": now.Add(-time.Minute),
		"duration-sec": "not a number",
	})
	require.NoError(t, err)

	snapshot, err := r.Read(ctx, uid)
	require.NoError(t, err)
	response, err := Aggregate(snapshot, fixtureAccount())
	require.NoError(t, err)
	require.True(t, response.Partial)
	require.Equal(t, missingMetric(SourceUnavailable), response.Summary.Data.Today)
	require.Equal(t, missingMetric(SourceUnavailable), response.Summary.Data.Week)
	require.Equal(t, Unavailable, response.Recent7Days.Availability)
	expectSeconds(t, response.Summary.Data.Lifetime, 600)
}

func TestSnapshotMissingUserSkipsCorruptSeatAndHistory(t *testing.T) {
	r, uid := snapshotFixture(t)
	var stats SnapshotReadObservation
	var reports int
	r.Observe = func(observation SnapshotReadObservation) {
		stats = observation
		reports++
	}
	if _, err := r.Client.Collection("seats").Doc(uid).Set(context.Background(), map[string]any{"user-id": uid, "seat-id": "invalid"}); err != nil {
		t.Fatal(err)
	}
	s, err := r.Read(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	if s.AsOf.IsZero() || s.User != nil || s.Seat != nil || s.SeatInconsistent || len(s.Segments) != 0 {
		t.Fatal("unregistered lookup scanned other collections or lost readTime")
	}
	require.Equal(t, 1, reports)
	require.Equal(t, 1, stats.UserLookups)
	require.Zero(t, stats.SeatQueries)
	require.Zero(t, stats.SegmentQueries)
	require.Zero(t, stats.SeatsReturned)
	require.Zero(t, stats.SegmentsReturned)
}

func TestSnapshotQueriesOnlyIdentityAndIntersectingWindow(t *testing.T) {
	r, uid := snapshotFixture(t)
	var stats SnapshotReadObservation
	var reports int
	r.Observe = func(observation SnapshotReadObservation) {
		stats = observation
		reports++
	}
	capturedAt := time.Now().UTC()
	if _, err := r.Client.Collection("users").Doc(uid).Set(context.Background(), repository.UserDoc{TotalStudySec: 600}); err != nil {
		t.Fatal(err)
	}
	segments := snapshotQuerySegments(uid, capturedAt)
	for i, segment := range segments {
		if _, err := r.Client.Collection("work-segments").Doc(uid+strconv.Itoa(i)).Set(context.Background(), segment); err != nil {
			t.Fatal(err)
		}
	}
	s, err := r.Read(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	if s.HistoryUnavailable || len(s.Segments) != 1 || s.Segments[0].UserID != uid {
		t.Fatal("snapshot query did not enforce user and bounded overlap window")
	}
	require.Equal(t, 1, reports)
	require.Equal(t, 1, stats.UserLookups)
	require.Equal(t, 2, stats.SeatQueries)
	require.Equal(t, 1, stats.SegmentQueries)
	require.Equal(t, 1, stats.SegmentsReturned)
	require.Zero(t, stats.SeatsReturned)
	response, err := Aggregate(s, fixtureAccount())
	if err != nil {
		t.Fatal(err)
	}
	// JSTの午前0時付近のスナップショットでは、この1分を昨日に数える場合がある。
	// クエリ仕様では直近日の合計を維持し、正確な日別配分は固定時計のテストで別途確認する。
	expectRecentSeconds(t, response.Recent7Days, 60)
	expectSeconds(t, response.Summary.Data.Lifetime, 600)
	if !response.GeneratedAt.Equal(s.AsOf) {
		t.Fatal("snapshot timestamp changed")
	}
}

func TestSnapshotDetectsMultipleSeatsAndHistoryOverflow(t *testing.T) {
	r, uid := snapshotFixture(t)
	ctx := context.Background()
	now := time.Now().UTC().Add(-time.Hour)
	if _, err := r.Client.Collection("users").Doc(uid).Set(ctx, repository.UserDoc{TotalStudySec: 600}); err != nil {
		t.Fatal(err)
	}
	seat := repository.SeatDoc{UserID: uid, SeatID: 1, State: repository.WorkState, EnteredAt: now, CurrentStateStartedAt: now, CurrentSegmentStartedAt: now}
	for _, collection := range []string{"seats", "member-seats"} {
		if _, err := r.Client.Collection(collection).Doc(uid).Set(ctx, seat); err != nil {
			t.Fatal(err)
		}
	}
	s, err := r.Read(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if !s.SeatInconsistent {
		t.Fatal("multiple room memberships accepted")
	}
	for _, collection := range []string{"seats", "member-seats"} {
		if _, err := r.Client.Collection(collection).Doc(uid).Delete(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for base := 0; base < HistoryReadLimit+4; base += 400 {
		err := r.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
			for i := base; i < base+400 && i < HistoryReadLimit+4; i++ {
				ref := r.Client.Collection("work-segments").Doc(uid + strconv.Itoa(i))
				if err := tx.Set(ref, repository.WorkSegmentDoc{UserID: uid, StartedAt: now, EndedAt: now.Add(time.Second), DurationSec: 1, SegmentType: repository.WorkState}); err != nil {
					return fmt.Errorf("seed bounded history: %w", err)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	s, err = r.Read(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Segments) != HistoryReadLimit {
		t.Fatalf("read %d segments; must stop at %d", len(s.Segments), HistoryReadLimit)
	}
	response, err := Aggregate(s, fixtureAccount())
	if err != nil {
		t.Fatal(err)
	}
	if *response.Summary.Data.Today.ReasonCode != HistoryLimitExceeded {
		t.Fatal("1000 overflow not detected")
	}
	expectSeconds(t, response.Summary.Data.Lifetime, 600)
}

func TestSnapshotKeepsUserSeatAndHistoryAtomicAtExit(t *testing.T) {
	r, uid := snapshotFixture(t)
	ctx := context.Background()
	start := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	userRef := r.Client.Collection("users").Doc(uid)
	seatRef := r.Client.Collection("seats").Doc(uid)
	if _, err := userRef.Set(ctx, repository.UserDoc{TotalStudySec: 100}); err != nil {
		t.Fatal(err)
	}
	if _, err := seatRef.Set(ctx, repository.SeatDoc{UserID: uid, SeatID: 1, State: repository.WorkState, EnteredAt: start, CurrentStateStartedAt: start, CurrentSegmentStartedAt: start}); err != nil {
		t.Fatal(err)
	}
	before, err := r.Read(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	closedAt := time.Now().UTC().Truncate(time.Second)
	err = r.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		if _, err := tx.Get(userRef); err != nil {
			return fmt.Errorf("emulator fixture transaction: %w", err)
		}
		if _, err := tx.Get(seatRef); err != nil {
			return fmt.Errorf("emulator fixture transaction: %w", err)
		}
		if err := tx.Set(userRef, repository.UserDoc{TotalStudySec: 100 + int(closedAt.Sub(start)/time.Second)}); err != nil {
			return fmt.Errorf("emulator fixture transaction: %w", err)
		}
		if err := tx.Delete(seatRef); err != nil {
			return fmt.Errorf("emulator fixture transaction: %w", err)
		}
		return tx.Create(r.Client.Collection("work-segments").Doc(uid), repository.WorkSegmentDoc{UserID: uid, SegmentType: repository.WorkState, StartedAt: start, EndedAt: closedAt, DurationSec: int(closedAt.Sub(start) / time.Second)})
	})
	if err != nil {
		t.Fatal(err)
	}
	after, err := r.Read(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if before.Seat == nil || len(before.Segments) != 0 || before.User.TotalStudySec != 100 {
		t.Fatal("pre-exit snapshot included closed data")
	}
	if after.Seat != nil || len(after.Segments) != 1 {
		t.Fatal("post-exit snapshot mixed old seat with closed history")
	}
	response, err := Aggregate(after, fixtureAccount())
	if err != nil {
		t.Fatal(err)
	}
	expectSeconds(t, response.Summary.Data.Lifetime, int64(after.User.TotalStudySec))
}

func TestCurrentOnlySkipsHistoryAndFullReadReturnsNormalZero(t *testing.T) {
	r, uid := snapshotFixture(t)
	ctx := context.Background()
	userRef := r.Client.Collection("users").Doc(uid)
	_, err := userRef.Set(ctx, repository.UserDoc{WorkHistoryEpoch: repository.MonthlyWorkEpoch})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := userRef.Delete(context.Background())
		require.NoError(t, err)
	})
	var observed SnapshotReadObservation
	r.Observe = func(value SnapshotReadObservation) { observed = value }

	_, err = r.Read(context.WithValue(ctx, currentOnlyKey{}, true), uid)
	require.NoError(t, err)
	require.Equal(t, 2, observed.SeatQueries)
	require.Zero(t, observed.SegmentQueries)
	require.Zero(t, observed.MonthLookups)

	snapshot, err := r.Read(ctx, uid)
	require.NoError(t, err)
	require.Equal(t, 1, observed.SegmentQueries)
	require.Zero(t, observed.MonthLookups)
	response, err := Aggregate(snapshot, Section[Account]{})
	require.NoError(t, err)
	require.Equal(t, valueMetric(0), response.Summary.Data.Today)
	expectSeconds(t, response.Summary.Data.Week, 0)
	expectRecentSeconds(t, response.Recent7Days, 0)
}

func TestReadMonthReturnsOnlyTheUsersSegmentsTouchingThatMonth(t *testing.T) {
	r, uid := snapshotFixture(t)
	ctx := context.Background()
	other := uid + "-other"
	var refs []*firestore.DocumentRef
	t.Cleanup(func() {
		for _, ref := range refs {
			_, err := ref.Delete(context.Background())
			require.NoError(t, err)
		}
	})
	set := func(collection, id string, value any) {
		ref := r.Client.Collection(collection).Doc(id)
		refs = append(refs, ref)
		_, err := ref.Set(ctx, value)
		require.NoError(t, err)
	}
	set("users", uid, repository.UserDoc{})
	for name, segment := range map[string]repository.WorkSegmentDoc{
		"before":       monthSpan(repository.WorkState, "before", "2026-04-30 22:00:00", "2026-05-01 00:00:00"),
		"into-month":   monthSpan(repository.WorkState, "into-month", "2026-04-30 23:30:00", "2026-05-01 00:30:00"),
		"inside":       monthSpan(repository.BreakState, "inside", "2026-05-15 10:00:00", "2026-05-15 10:20:00"),
		"out-of-month": monthSpan(repository.WorkState, "out-of-month", "2026-05-31 23:00:00", "2026-06-01 02:00:00"),
		"after":        monthSpan(repository.WorkState, "after", "2026-06-01 02:00:00", "2026-06-01 03:00:00"),
	} {
		// 重なりの判定ではなく検索の範囲を確かめるため、beforeとinto-monthは意図して重ねている。
		segment.UserID = uid
		set("work-segments", uid+name, segment)
		segment.UserID = other
		set("work-segments", other+name, segment)
	}
	var stats SnapshotReadObservation
	r.Observe = func(observation SnapshotReadObservation) { stats = observation }

	start := jst("2026-05-01 00:00:00")
	s, err := r.ReadMonth(ctx, uid, start, start.AddDate(0, 1, 0))
	require.NoError(t, err)
	var names []string
	for _, segment := range s.Segments {
		require.Equal(t, uid, segment.UserID)
		names = append(names, segment.WorkName)
	}
	require.Equal(t, []string{"into-month", "inside", "out-of-month"}, names)
	require.Equal(t, 1, stats.UserLookups)
	require.Equal(t, 2, stats.SeatQueries)
	require.Equal(t, 2, stats.SegmentQueries)
	require.Equal(t, 4, stats.SegmentsReturned)

	month := aggregateMonth(s, start, "2026-10")
	require.Len(t, month.Days, 31)
	expectSeconds(t, month.Total, 1800+3600)
	require.Equal(t, 3, *month.ActiveDays)
	require.Equal(t, []WorkNameTotal{{"out-of-month", 3600}, {"into-month", 1800}}, month.WorkNames)
}

// monthSegments は合成の区間を書き、終了時に消す。
func monthSegments(t *testing.T, r *FirestoreSnapshotReader, uid string, segments ...repository.WorkSegmentDoc) {
	t.Helper()
	ctx := context.Background()
	writer := r.Client.BulkWriter(ctx)
	refs := make([]*firestore.DocumentRef, len(segments))
	for i, segment := range segments {
		segment.UserID = uid
		refs[i] = r.Client.Collection("work-segments").NewDoc()
		_, err := writer.Set(refs[i], segment)
		require.NoError(t, err)
	}
	writer.End()
	t.Cleanup(func() {
		writer := r.Client.BulkWriter(context.Background())
		for _, ref := range refs {
			_, err := writer.Delete(ref)
			require.NoError(t, err)
		}
		writer.End()
	})
}

func monthReader(t *testing.T) (*FirestoreSnapshotReader, string, *SnapshotReadObservation) {
	t.Helper()
	r, uid := snapshotFixture(t)
	user := r.Client.Collection("users").Doc(uid)
	_, err := user.Set(context.Background(), repository.UserDoc{})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := user.Delete(context.Background())
		require.NoError(t, err)
	})
	stats := &SnapshotReadObservation{}
	r.Observe = func(observation SnapshotReadObservation) { *stats = observation }
	return r, uid, stats
}

// 検索条件に合わず捨てられる項目があると、返る件数に現れない走査が増える。
// 後の月の区間も返る件数に含めたうえで一定であることを確かめ、走査の量も一定であることを示す。
func TestReadPastMonthCostDoesNotGrowWithLaterMonths(t *testing.T) {
	r, uid, stats := monthReader(t)
	start := jst("2026-05-01 00:00:00")
	later := func(from time.Time, count int) []repository.WorkSegmentDoc {
		segments := make([]repository.WorkSegmentDoc, count)
		for i := range segments {
			at := from.Add(time.Duration(i) * time.Minute)
			segments[i] = repository.WorkSegmentDoc{SegmentType: repository.WorkState, WorkName: "later", StartedAt: at, EndedAt: at.Add(time.Minute), DurationSec: 60}
		}
		return segments
	}
	read := func() MonthResponse {
		s, err := r.ReadMonth(context.Background(), uid, start, start.AddDate(0, 1, 0))
		require.NoError(t, err)
		return aggregateMonth(s, start, "2026-10")
	}
	monthSegments(t, r, uid, monthSpan(repository.WorkState, "across", "2026-05-31 23:00:00", "2026-06-01 01:00:00"))
	before := read()
	require.Equal(t, 1, stats.SegmentsReturned)

	monthSegments(t, r, uid, later(jst("2026-06-01 01:00:00"), 50)...)
	few := read()
	require.Equal(t, monthEndLookahead, stats.SegmentsReturned)
	monthSegments(t, r, uid, later(jst("2026-07-01 00:00:00"), 1200)...)
	many := read()
	require.Equal(t, monthEndLookahead, stats.SegmentsReturned)
	require.Equal(t, 2, stats.SegmentQueries)

	expectSeconds(t, before.Total, 3600)
	for _, month := range []MonthResponse{few, many} {
		month.GeneratedAt = before.GeneratedAt
		require.Equal(t, before, month)
	}
}

func TestReadPastMonthKeepsBoundarySegmentsAndOverlapDetection(t *testing.T) {
	start := jst("2026-05-01 00:00:00")
	for _, tc := range []struct {
		name     string
		segments []repository.WorkSegmentDoc
		total    int64
		bad      []string
	}{
		{"both edges", []repository.WorkSegmentDoc{
			monthSpan(repository.WorkState, "in", "2026-04-30 23:00:00", "2026-05-01 01:00:00"),
			monthSpan(repository.WorkState, "out", "2026-05-31 22:00:00", "2026-06-01 02:00:00"),
		}, 3600 + 7200, nil},
		{"ends exactly at the end of the month", []repository.WorkSegmentDoc{
			monthSpan(repository.WorkState, "last", "2026-05-31 23:00:00", "2026-06-01 00:00:00"),
			monthSpan(repository.WorkState, "next", "2026-06-01 00:00:00", "2026-06-01 01:00:00"),
		}, 3600, nil},
		{"longer than the month", []repository.WorkSegmentDoc{
			monthSpan(repository.WorkState, "long", "2026-04-01 00:00:00", "2026-07-15 00:00:00"),
		}, 31 * 86400, nil},
		{"two segments across the start", []repository.WorkSegmentDoc{
			monthSpan(repository.WorkState, "a", "2026-04-30 22:00:00", "2026-05-01 01:00:00"),
			monthSpan(repository.WorkState, "b", "2026-04-30 23:00:00", "2026-05-01 02:00:00"),
		}, 0, []string{"2026-05-01"}},
		{"two segments across the end", []repository.WorkSegmentDoc{
			monthSpan(repository.WorkState, "a", "2026-05-31 22:00:00", "2026-06-01 01:00:00"),
			monthSpan(repository.WorkState, "b", "2026-05-31 23:00:00", "2026-06-01 02:00:00"),
		}, 0, []string{"2026-05-31"}},
		{"across the end while the next month has nested records", []repository.WorkSegmentDoc{
			monthSpan(repository.WorkState, "inside", "2026-05-31 22:30:00", "2026-05-31 23:30:00"),
			monthSpan(repository.WorkState, "outer", "2026-05-31 22:00:00", "2026-06-01 05:00:00"),
			monthSpan(repository.WorkState, "nested-1", "2026-06-01 01:00:00", "2026-06-01 02:00:00"),
			monthSpan(repository.WorkState, "nested-2", "2026-06-01 02:00:00", "2026-06-01 03:00:00"),
		}, 0, []string{"2026-05-31"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, uid, _ := monthReader(t)
			monthSegments(t, r, uid, tc.segments...)
			s, err := r.ReadMonth(context.Background(), uid, start, start.AddDate(0, 1, 0))
			require.NoError(t, err)
			month := aggregateMonth(s, start, "2026-10")
			var bad []string
			for _, day := range month.Days {
				if day.Availability != Available {
					require.Equal(t, DataInconsistent, *day.ReasonCode)
					bad = append(bad, day.Date)
				}
			}
			require.Equal(t, tc.bad, bad)
			if tc.bad == nil {
				expectSeconds(t, month.Total, tc.total)
			} else {
				require.Nil(t, month.Total.WorkSec)
			}
		})
	}
}

func TestReadPastMonthReportsTheLimitInsteadOfAShortTotal(t *testing.T) {
	r, uid, stats := monthReader(t)
	start := jst("2026-05-01 00:00:00")
	segments := make([]repository.WorkSegmentDoc, HistoryReadLimit-1)
	for i := range segments {
		at := start.Add(time.Duration(i) * time.Minute)
		segments[i] = repository.WorkSegmentDoc{SegmentType: repository.WorkState, StartedAt: at, EndedAt: at.Add(time.Minute), DurationSec: 60}
	}
	monthSegments(t, r, uid, segments...)
	s, err := r.ReadMonth(context.Background(), uid, start, start.AddDate(0, 1, 0))
	require.NoError(t, err)
	expectSeconds(t, aggregateMonth(s, start, "2026-10").Total, 60*int64(len(segments)))

	// 月末をまたぐ1件を足した合計が上限に達したら、欠けた合計を出さない。
	monthSegments(t, r, uid, monthSpan(repository.WorkState, "across", "2026-05-31 23:00:00", "2026-06-01 01:00:00"))
	s, err = r.ReadMonth(context.Background(), uid, start, start.AddDate(0, 1, 0))
	require.NoError(t, err)
	require.Equal(t, missingMetric(HistoryLimitExceeded), aggregateMonth(s, start, "2026-10").Total)
	require.Equal(t, HistoryReadLimit, stats.SegmentsReturned)
}

// 月末をまたいで重なる2件が同時に終わる記録では、2件とも先頭の一定件数に入るまでだけ重複を検出できる。
func TestReadPastMonthDetectsBoundaryOverlapOnlyWithinTheLookahead(t *testing.T) {
	start := jst("2026-05-01 00:00:00")
	for _, tc := range []struct {
		earlier int
		want    Metric
	}{
		{monthEndLookahead - 2, missingMetric(DataInconsistent)},
		{monthEndLookahead - 1, valueMetric(3600)},
	} {
		t.Run(strconv.Itoa(tc.earlier), func(t *testing.T) {
			r, uid, stats := monthReader(t)
			segments := []repository.WorkSegmentDoc{
				monthSpan(repository.WorkState, "a", "2026-05-31 23:00:00", "2026-06-01 00:11:00"),
				monthSpan(repository.WorkState, "b", "2026-05-31 23:30:00", "2026-06-01 00:11:00"),
			}
			for i := range tc.earlier {
				at := jst("2026-06-01 00:00:00").Add(time.Duration(i) * time.Minute)
				segments = append(segments, repository.WorkSegmentDoc{SegmentType: repository.WorkState, StartedAt: at, EndedAt: at.Add(time.Minute), DurationSec: 60})
			}
			monthSegments(t, r, uid, segments...)
			s, err := r.ReadMonth(context.Background(), uid, start, start.AddDate(0, 1, 0))
			require.NoError(t, err)
			require.Equal(t, monthEndLookahead, stats.SegmentsReturned)
			require.Equal(t, tc.want, aggregateMonth(s, start, "2026-10").Total)
		})
	}
}
