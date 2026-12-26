package mypage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
	"app.modules/core/timeutil"
)

func jst(value string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04:05", value, timeutil.JapanLocation())
	if err != nil {
		panic(err)
	}
	return t
}

func monthSpan(state repository.SeatState, name, start, end string) repository.WorkSegmentDoc {
	from, to := jst(start), jst(end)
	return repository.WorkSegmentDoc{UserID: "synthetic", SegmentType: state, WorkName: name, StartedAt: from, EndedAt: to, DurationSec: int(to.Sub(from) / time.Second)}
}

func monthFixture(asOf string, segments ...repository.WorkSegmentDoc) WorkSnapshot {
	return WorkSnapshot{AsOf: jst(asOf), UID: "synthetic", User: &repository.UserDoc{}, Segments: segments}
}

func aggregateOctober(s WorkSnapshot) MonthResponse {
	return aggregateMonth(s, jst("2026-10-01 00:00:00"), "2026-10")
}

func TestMonthCutsSegmentsAtJSTMidnightAndKeepsEveryTotalEqual(t *testing.T) {
	s := monthFixture("2026-10-03 12:00:00",
		monthSpan(repository.WorkState, "数学", "2026-10-01 23:30:00", "2026-10-02 00:45:00"),
		monthSpan(repository.BreakState, "数学", "2026-10-02 00:45:00", "2026-10-02 01:00:00"),
		monthSpan(repository.WorkState, "英語", "2026-10-02 01:00:00", "2026-10-02 01:30:00"),
	)
	r := aggregateOctober(s)

	require.Equal(t, Available, r.Availability)
	require.Len(t, r.Days, 3)
	require.Equal(t, []string{"2026-10-01", "2026-10-02", "2026-10-03"}, []string{r.Days[0].Date, r.Days[1].Date, r.Days[2].Date})
	expectSeconds(t, r.Days[0].Metric, 1800)
	expectSeconds(t, r.Days[1].Metric, 4500)
	expectSeconds(t, r.Days[2].Metric, 0)
	expectSeconds(t, r.Total, 6300)
	midnight := jst("2026-10-02 00:00:00").UTC()
	require.Equal(t, []MonthSegment{{Type: repository.WorkState, StartedAt: jst("2026-10-01 23:30:00").UTC(), EndedAt: midnight, WorkName: ptr("数学"), DurationSec: 1800, ContinuesToNextDay: true}}, r.Days[0].Segments)
	require.Len(t, r.Days[1].Segments, 3)
	require.Equal(t, MonthSegment{Type: repository.WorkState, StartedAt: midnight, EndedAt: jst("2026-10-02 00:45:00").UTC(), WorkName: ptr("数学"), DurationSec: 2700, ContinuesFromPreviousDay: true}, r.Days[1].Segments[0])
	require.Nil(t, r.Days[1].Segments[1].WorkName)
	require.Empty(t, r.Days[2].Segments)
}

// 秒未満の端がある区間を日ごとに切っても、直近7日の表示と月の表示が食い違わない。
func TestMonthDaysMatchRecentDaysForFractionalSegments(t *testing.T) {
	s := monthFixture("2026-10-06 12:00:00")
	start := jst("2026-10-04 23:59:30").Add(400 * time.Millisecond)
	end := jst("2026-10-05 00:00:30").Add(300 * time.Millisecond)
	s.Segments = []repository.WorkSegmentDoc{{UserID: s.UID, SegmentType: repository.WorkState, StartedAt: start, EndedAt: end, DurationSec: int(end.Sub(start) / time.Second)}}
	home, err := Aggregate(s, fixtureAccount())
	require.NoError(t, err)
	r := aggregateOctober(s)
	days := map[string]Metric{}
	for _, day := range r.Days {
		days[day.Date] = day.Metric
	}
	for _, day := range home.Recent7Days.Data {
		if metric, ok := days[day.Date]; ok {
			require.Equal(t, day.Metric, metric, day.Date)
		}
	}
}

func TestMonthDoesNotRevealThePreviousMonth(t *testing.T) {
	r := aggregateOctober(monthFixture("2026-10-01 09:00:00",
		monthSpan(repository.WorkState, "前月から", "2026-09-30 22:10:00", "2026-10-01 01:00:00"),
	))
	require.Len(t, r.Days, 1)
	segment := r.Days[0].Segments[0]
	require.True(t, segment.ContinuesFromPreviousDay)
	require.Equal(t, jst("2026-10-01 00:00:00").UTC(), segment.StartedAt)
	expectSeconds(t, r.Total, 3600)
	body, err := json.Marshal(r)
	require.NoError(t, err)
	require.NotContains(t, string(body), "2026-09-30T13:10")
}

func TestMonthStopsPastMonthAtItsLastMidnight(t *testing.T) {
	s := monthFixture("2026-11-01 02:00:00")
	s.Seat = &repository.SeatDoc{UserID: s.UID, SeatID: 1, State: repository.WorkState, WorkName: "続き", EnteredAt: jst("2026-10-31 23:00:00"), CurrentStateStartedAt: jst("2026-10-31 23:00:00"), CurrentSegmentStartedAt: jst("2026-10-31 23:00:00")}
	r := aggregateMonth(s, jst("2026-10-01 00:00:00"), "2026-11")
	require.Len(t, r.Days, 31)
	expectSeconds(t, r.Total, 3600)
	last := r.Days[30].Segments[0]
	require.True(t, last.ContinuesToNextDay)
	require.False(t, last.Ongoing)
	require.Equal(t, jst("2026-11-01 00:00:00").UTC(), last.EndedAt)
}

func TestMonthShowsOngoingSegmentUntilTheSnapshot(t *testing.T) {
	for _, state := range []repository.SeatState{repository.WorkState, repository.BreakState} {
		s := monthFixture("2026-10-02 10:00:00")
		started := jst("2026-10-02 09:15:00")
		s.Seat = &repository.SeatDoc{UserID: s.UID, SeatID: 1, State: state, EnteredAt: started, CurrentStateStartedAt: started, CurrentSegmentStartedAt: started}
		r := aggregateOctober(s)
		segment := r.Days[1].Segments[0]
		require.True(t, segment.Ongoing)
		require.Equal(t, s.AsOf.UTC(), segment.EndedAt)
		require.EqualValues(t, 2700, segment.DurationSec)
		if state == repository.WorkState {
			require.Equal(t, ptr(""), segment.WorkName)
			expectSeconds(t, r.Total, 2700)
		} else {
			require.Nil(t, segment.WorkName)
			expectSeconds(t, r.Total, 0)
		}
	}
}

func TestMonthKeepsWorkNamesExactlyAsWritten(t *testing.T) {
	names := []string{"math", "Math", strings.Repeat("長い作業名", 40)}
	r := aggregateOctober(monthFixture("2026-10-02 12:00:00",
		monthSpan(repository.WorkState, names[0], "2026-10-01 09:00:00", "2026-10-01 10:00:00"),
		monthSpan(repository.WorkState, names[1], "2026-10-01 10:00:00", "2026-10-01 11:00:00"),
		monthSpan(repository.WorkState, names[2], "2026-10-01 11:00:00", "2026-10-01 13:00:00"),
	))
	require.Len(t, r.Days[0].Segments, len(names))
	for i, segment := range r.Days[0].Segments {
		require.Equal(t, names[i], *segment.WorkName)
	}
}

// 来た日の数と作業名ごとの時間は、画面で使わなくても応答に載せない。名前を変えて足した場合も見つけるため、項目の全体を比べる。
func TestMonthResponseCarriesOnlyTotalAndDays(t *testing.T) {
	h, _, _, _ := monthBoundary()
	w := boundaryRequest(h, http.MethodGet, monthPath, "")
	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	var days []map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body["days"], &days))
	require.NotEmpty(t, days)
	var total map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body["total"], &total))

	keys := func(object map[string]json.RawMessage) []string { return slices.Collect(maps.Keys(object)) }
	require.ElementsMatch(t, []string{"generatedAt", "timezone", "month", "currentMonth", "firstMonth", "availability", "reasonCode", "total", "days"}, keys(body))
	require.ElementsMatch(t, []string{"availability", "reasonCode", "workSec"}, keys(total))
	require.ElementsMatch(t, []string{"date", "availability", "reasonCode", "workSec", "segments"}, keys(days[0]))
}

func TestMonthEmptyIsAvailableZeroButMissingSourcesAreNot(t *testing.T) {
	empty := aggregateOctober(monthFixture("2026-10-05 12:00:00"))
	require.Equal(t, Available, empty.Availability)
	require.Len(t, empty.Days, 5)
	expectSeconds(t, empty.Total, 0)

	for reason, change := range map[string]func(*WorkSnapshot){
		SourceUnavailable:    func(s *WorkSnapshot) { s.HistoryUnavailable = true },
		HistoryLimitExceeded: func(s *WorkSnapshot) { s.Segments = make([]repository.WorkSegmentDoc, HistoryReadLimit) },
		DataInconsistent:     func(s *WorkSnapshot) { s.SeatInconsistent = true },
	} {
		s := monthFixture("2026-10-05 12:00:00")
		change(&s)
		r := aggregateOctober(s)
		require.Equal(t, Unavailable, r.Availability, reason)
		require.Equal(t, missingMetric(reason), r.Total)
		for _, day := range r.Days {
			require.Equal(t, missingMetric(reason), day.Metric)
			require.Empty(t, day.Segments)
		}
	}
}

func TestMonthInconsistentDayHidesTotalsButKeepsOtherDays(t *testing.T) {
	broken := monthSpan(repository.WorkState, "重なり", "2026-10-02 09:00:00", "2026-10-02 10:00:00")
	r := aggregateOctober(monthFixture("2026-10-03 12:00:00",
		monthSpan(repository.WorkState, "正常", "2026-10-01 09:00:00", "2026-10-01 10:00:00"), broken, broken))
	require.Equal(t, Partial, r.Availability)
	expectSeconds(t, r.Days[0].Metric, 3600)
	require.Equal(t, missingMetric(DataInconsistent), r.Days[1].Metric)
	require.Empty(t, r.Days[1].Segments)
	require.Equal(t, missingMetric(DataInconsistent), r.Total)
}

type monthReaderFunc func(context.Context, string, time.Time, time.Time) (WorkSnapshot, error)

func (f monthReaderFunc) ReadMonth(ctx context.Context, uid string, start, end time.Time) (WorkSnapshot, error) {
	return f(ctx, uid, start, end)
}

type premiumFunc func(context.Context, string) (bool, error)

func (f premiumFunc) AllowsPastMonths(ctx context.Context, uid string) (bool, error) {
	return f(ctx, uid)
}

type monthRead struct {
	uid        string
	start, end time.Time
}

// 固定時計は 2026-10-06 12:00 JST。
func monthBoundary() (*HTTPHandler, *boundaryStore, *boundaryVerifier, *[]monthRead) {
	h, store, verifier, _ := boundaryFixture()
	reads := &[]monthRead{}
	h.Months = &MonthlyHistory{Premium: closedPremiumGate{}, Reader: monthReaderFunc(func(_ context.Context, uid string, start, end time.Time) (WorkSnapshot, error) {
		*reads = append(*reads, monthRead{uid, start, end})
		return workFixture(), nil
	})}
	return h, store, verifier, reads
}

func TestMonthRouteIsUnknownUnlessEnabled(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		for _, query := range []string{"", "?month=2026-10", "?month=2026-09"} {
			h, store, verifier, _ := boundaryFixture()
			off, unknown := boundaryRequest(h, method, monthPath+query, ""), boundaryRequest(h, method, "/api/mypage/unknown"+query, "")
			require.Equal(t, http.StatusNotFound, off.Code)
			offID, unknownID := off.Header().Get("X-Request-Id"), unknown.Header().Get("X-Request-Id")
			require.Equal(t, strings.ReplaceAll(unknown.Body.String(), unknownID, ""), strings.ReplaceAll(off.Body.String(), offID, ""))
			off.Header().Del("X-Request-Id")
			unknown.Header().Del("X-Request-Id")
			require.Equal(t, unknown.Header(), off.Header())
			require.Zero(t, verifier.appCalls+verifier.tokenCalls+store.reads)
		}
	}
}

// 月の記録を有効にしても、既存のホームの応答は1バイトも変わらない。
func TestMonthDoesNotChangeTheExistingHome(t *testing.T) {
	off, _, _, _ := boundaryFixture()
	on, _, _, reads := monthBoundary()
	for _, path := range []string{"/api/mypage", "/api/mypage?view=current"} {
		before, after := boundaryRequest(off, http.MethodGet, path, ""), boundaryRequest(on, http.MethodGet, path, "")
		require.Equal(t, http.StatusOK, after.Code)
		require.Equal(t, before.Body.String(), after.Body.String())
	}
	require.Empty(t, *reads)
}

func TestMonthReadsOnlyTheAuthenticatedUserForTheCurrentJSTMonth(t *testing.T) {
	for _, query := range []string{"", "?month=2026-10"} {
		h, _, _, reads := monthBoundary()
		h.Months.Premium = premiumFunc(func(context.Context, string) (bool, error) {
			t.Fatal("current month must not depend on the premium decision")
			return false, nil
		})
		w := boundaryRequest(h, http.MethodGet, monthPath+query, "")
		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
		require.Len(t, *reads, 1)
		require.Equal(t, "synthetic", (*reads)[0].uid)
		require.True(t, (*reads)[0].start.Equal(jst("2026-10-01 00:00:00")))
		require.True(t, (*reads)[0].end.Equal(jst("2026-11-01 00:00:00")))
	}
}

func TestMonthCurrentMonthFollowsJSTNotUTC(t *testing.T) {
	h, _, _, reads := monthBoundary()
	h.Auth.Now = func() time.Time { return jst("2026-11-01 00:00:01") }
	require.Equal(t, "PREMIUM_REQUIRED", responseCode(t, boundaryRequest(h, http.MethodGet, monthPath+"?month=2026-10", "")))
	require.Empty(t, *reads)
	boundaryRequest(h, http.MethodGet, monthPath, "")
	require.True(t, (*reads)[0].start.Equal(jst("2026-11-01 00:00:00")))
}

// 判定した今月と読み取った時点の月が違えば、どちら向きのずれでも、どの指定でも記録を返さない。
func TestMonthDiscardsRecordsReadInAnotherMonthThanTheDecision(t *testing.T) {
	for _, tc := range []struct{ name, query, now, asOf string }{
		{"omitted, month ended while reading", "", "2026-10-31 23:59:59", "2026-11-01 00:00:01"},
		{"explicit, month ended while reading", "?month=2026-10", "2026-10-31 23:59:59", "2026-11-01 00:00:01"},
		{"allowed past month, month ended while reading", "?month=2026-09", "2026-10-31 23:59:59", "2026-11-01 00:00:01"},
		{"omitted, server clock ahead", "", "2026-11-01 00:00:01", "2026-10-31 23:59:59"},
		{"explicit, server clock ahead", "?month=2026-11", "2026-11-01 00:00:01", "2026-10-31 23:59:59"},
		{"allowed past month, server clock ahead", "?month=2026-10", "2026-11-01 00:00:01", "2026-10-31 23:59:59"},
		{"first instant of the month", "", "2026-11-01 00:00:00", "2026-11-01 00:00:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, _, _ := monthBoundary()
			h.Auth.Now = func() time.Time { return jst(tc.now) }
			reads := 0
			h.Months = newMonthlyHistory(monthReaderFunc(func(context.Context, string, time.Time, time.Time) (WorkSnapshot, error) {
				reads++
				return monthFixture(tc.asOf, monthSpan(repository.WorkState, "secret-name", "2026-10-31 22:00:00", "2026-10-31 23:00:00")), nil
			}), premiumFunc(func(context.Context, string) (bool, error) { return true, nil }))
			w := boundaryRequest(h, http.MethodGet, monthPath+tc.query, "")
			require.Equal(t, http.StatusServiceUnavailable, w.Code)
			require.Equal(t, "TEMPORARY_UNAVAILABLE", responseCode(t, w))
			require.NotContains(t, w.Body.String(), "secret-name")
			require.Equal(t, 1, reads)
		})
	}
}

// 本人確認の間に月が替わったら、受け付けた時刻ではなく判定の直前の時刻で今月を決める。
func TestMonthDecidesTheCurrentMonthAfterAuthentication(t *testing.T) {
	for query, want := range map[string]string{"": "", "?month=2026-10": "PREMIUM_REQUIRED"} {
		h, store, _, reads := monthBoundary()
		h.Auth.Now = func() time.Time {
			if store.reads == 0 {
				return jst("2026-10-31 23:59:59")
			}
			return jst("2026-11-01 00:00:01")
		}
		w := boundaryRequest(h, http.MethodGet, monthPath+query, "")
		if want != "" {
			require.Equal(t, want, responseCode(t, w))
			require.Empty(t, *reads)
			continue
		}
		require.Len(t, *reads, 1)
		require.True(t, (*reads)[0].start.Equal(jst("2026-11-01 00:00:00")))
	}
}

func TestPastMonthNeverReachesTheReaderWithoutPermission(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		status     int
		gate       PremiumGate
	}{
		{"default", "PREMIUM_REQUIRED", http.StatusForbidden, closedPremiumGate{}},
		{"missing", "PREMIUM_REQUIRED", http.StatusForbidden, nil},
		{"failed", "TEMPORARY_UNAVAILABLE", http.StatusServiceUnavailable, premiumFunc(func(context.Context, string) (bool, error) { return true, errors.New("private membership detail") })},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, _, reads := monthBoundary()
			h.Months.Premium = tc.gate
			w := boundaryRequest(h, http.MethodGet, monthPath+"?month=2026-09", "")
			require.Equal(t, tc.status, w.Code)
			require.Equal(t, tc.want, responseCode(t, w))
			require.NotContains(t, w.Body.String(), "private")
			require.Empty(t, *reads)
		})
	}
}

func TestPastMonthIsReadOnlyForTheAllowedUser(t *testing.T) {
	h, _, verifier, reads := monthBoundary()
	h.Months.Premium = premiumFunc(func(_ context.Context, uid string) (bool, error) { return uid == "synthetic", nil })
	w := boundaryRequest(h, http.MethodGet, monthPath+"?month=2026-09", "")
	require.Equal(t, http.StatusOK, w.Code)
	var r MonthResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &r))
	require.Equal(t, []string{"2026-09", "2026-10", "2026-03"}, []string{r.Month, r.CurrentMonth, r.FirstMonth})
	require.Len(t, r.Days, 30)
	verifier.identity.UID = "other-synthetic"
	require.Equal(t, "PREMIUM_REQUIRED", responseCode(t, boundaryRequest(h, http.MethodGet, monthPath+"?month=2026-09", "")))
	require.Len(t, *reads, 1)
}

func TestMonthRejectsOtherInputBeforeReadingRecords(t *testing.T) {
	for _, query := range []string{
		"month=", "month=2026-1", "month=2026-13", "month=2026-00", "month=2026-10-01", "month=2026-10&uid=other", "uid=other",
		"uid=other&month=2026-10", "month=2026-10&month=2026-09", "month=%32026-10", "Month=2026-10", "view=current", "limit=5000",
		"month=2026-11", "month=2027-10", "month=2026-02", "month=0001-01",
	} {
		h, _, _, reads := monthBoundary()
		h.Months.Premium = premiumFunc(func(context.Context, string) (bool, error) { return true, nil })
		w := boundaryRequest(h, http.MethodGet, monthPath+"?"+query, "")
		require.Equal(t, http.StatusBadRequest, w.Code, query)
		require.Empty(t, *reads, query)
	}
	h, _, _, _ := monthBoundary()
	require.Equal(t, http.StatusMethodNotAllowed, boundaryRequest(h, http.MethodPost, monthPath, "").Code)
}

func TestMonthUsesTheSameAuthorizationAsHome(t *testing.T) {
	for want, change := range map[string]func(*HTTPHandler, *boundaryStore, *boundaryVerifier){
		"APP_CHECK_REQUIRED":         func(_ *HTTPHandler, _ *boundaryStore, v *boundaryVerifier) { v.appErr = errors.New("private") },
		"AUTH_REQUIRED":              func(_ *HTTPHandler, _ *boundaryStore, v *boundaryVerifier) { v.tokenErr = errors.New("private") },
		"WEB_ACCOUNT_REQUIRED":       func(_ *HTTPHandler, s *boundaryStore, _ *boundaryVerifier) { s.err = apiError("WEB_ACCOUNT_REQUIRED") },
		"PRIVACY_RECONSENT_REQUIRED": func(_ *HTTPHandler, s *boundaryStore, _ *boundaryVerifier) { s.account.TermsVersion = "old" },
		"SERVICE_ACCESS_RESTRICTED": func(h *HTTPHandler, _ *boundaryStore, _ *boundaryVerifier) {
			h.Auth.Access = restrictedAccess(nowForAccessTest(), false)
		},
		"DATA_DELETION_IN_PROGRESS": func(h *HTTPHandler, _ *boundaryStore, _ *boundaryVerifier) {
			h.Auth.Access = restrictedAccess(nowForAccessTest(), true)
		},
	} {
		h, s, v, reads := monthBoundary()
		change(h, s, v)
		w := boundaryRequest(h, http.MethodGet, monthPath, "")
		require.Equal(t, want, responseCode(t, w))
		require.NotContains(t, w.Body.String(), "private")
		require.Empty(t, *reads)
	}
}

func TestMonthRateLimitIsSeparateFromHome(t *testing.T) {
	h, _, _, reads := monthBoundary()
	for range 10 {
		require.Equal(t, http.StatusOK, boundaryRequest(h, http.MethodGet, monthPath, "").Code)
	}
	w := boundaryRequest(h, http.MethodGet, monthPath, "")
	require.Equal(t, http.StatusTooManyRequests, w.Code)
	require.Equal(t, "10", w.Header().Get("Retry-After"))
	require.Len(t, *reads, 10)
	require.Equal(t, http.StatusOK, boundaryRequest(h, http.MethodGet, "/api/mypage", "").Code)
}

func TestMonthReadFailureIsNotAnEmptyMonth(t *testing.T) {
	h, _, _, _ := monthBoundary()
	h.Months.Reader = monthReaderFunc(func(context.Context, string, time.Time, time.Time) (WorkSnapshot, error) {
		return WorkSnapshot{}, errors.New("private firestore detail")
	})
	w := boundaryRequest(h, http.MethodGet, monthPath, "")
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.NotContains(t, w.Body.String(), "private")
}

func TestMonthFixturesMatchWireTypes(t *testing.T) {
	paths, err := filepath.Glob("../../../docs/mypage/fixtures/month/*.json")
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	for _, path := range paths {
		input, err := os.ReadFile(path)
		require.NoError(t, err)
		var response MonthResponse
		decoder := json.NewDecoder(bytes.NewReader(input))
		decoder.DisallowUnknownFields()
		require.NoError(t, decoder.Decode(&response), path)
		output, err := json.Marshal(response)
		require.NoError(t, err)
		require.JSONEq(t, string(input), string(output), path)
	}
}

func TestMonthRelinkedWhileReadingIsNotReturnedToTheOldLogin(t *testing.T) {
	h, store, _, _ := monthBoundary()
	h.Months.Reader = monthReaderFunc(func(context.Context, string, time.Time, time.Time) (WorkSnapshot, error) {
		store.account.LinkGeneration = strings.Repeat("b", 64)
		return workFixture(), nil
	})
	w := boundaryRequest(h, http.MethodGet, monthPath, "")
	require.Equal(t, "AUTH_REQUIRED", responseCode(t, w))
	require.NotContains(t, w.Body.String(), "segments")
}
