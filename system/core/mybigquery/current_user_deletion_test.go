package mybigquery

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/bigquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

func TestCurrentArchiveDeletionUsesBoundParameterStableJobAndReread(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const project = "demo-youtube-study-space-ci"
	const channel = "UCsynthetic0000000000001"
	const operation = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	deletes, reads := 0, 0
	lostACK := true
	var queryBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var body any
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/tables/"):
			if !strings.HasSuffix(r.URL.Path, "/user-activity-history") {
				w.WriteHeader(404)
				assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": 404, "message": "not found"}}))
				return
			}
			body = map[string]any{"schema": map[string]any{"fields": []any{map[string]any{"name": "user_id", "type": "STRING"}}}}
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/datasets/"):
			body = map[string]any{"location": "US"}
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
			if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&queryBody)) {
				w.WriteHeader(500)
				return
			}
			configuration, ok := queryBody["configuration"].(map[string]any)
			if !assert.True(t, ok) {
				w.WriteHeader(500)
				return
			}
			config, ok := configuration["query"].(map[string]any)
			if !assert.True(t, ok) {
				w.WriteHeader(500)
				return
			}
			assert.NotContains(t, config["query"], LiveChatHistoryMainTableName, "retired raw archive table must not be a deletion target")
			assert.Equal(t, "DELETE FROM `"+project+".firestore_export.user-activity-history` WHERE user_id = @channel", config["query"])
			assert.NotContains(t, config["query"], channel)
			params, ok := config["queryParameters"].([]any)
			if !assert.True(t, ok) {
				w.WriteHeader(500)
				return
			}
			parameter, ok := params[0].(map[string]any)
			if !assert.True(t, ok) {
				w.WriteHeader(500)
				return
			}
			value, ok := parameter["parameterValue"].(map[string]any)
			if !assert.True(t, ok) {
				w.WriteHeader(500)
				return
			}
			assert.Equal(t, channel, value["value"])
			deletes++
			body = queryBody
			queryBody["status"] = map[string]any{"state": "DONE"}
			if lostACK {
				lostACK = false
				w.WriteHeader(409)
				assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": 409, "message": "job already exists"}}))
				return
			}
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs/"):
			body = queryBody
		case (r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/queries")) || (r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/queries/")):
			if r.Method == http.MethodPost {
				reads++
			}
			body = map[string]any{"jobComplete": true, "totalRows": "1", "schema": map[string]any{"fields": []any{map[string]any{"name": "row_count", "type": "INTEGER"}}}, "rows": []any{map[string]any{"f": []any{map[string]any{"v": "0"}}}}}
		default:
			t.Errorf("unexpected synthetic SDK request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
			return
		}
		assert.NoError(t, json.NewEncoder(w).Encode(body))
	}))
	defer server.Close()
	client, err := bigquery.NewClient(ctx, project, option.WithEndpoint(server.URL), option.WithoutAuthentication())
	require.NoError(t, err)
	defer client.Close() //nolint:errcheck // Synthetic client.
	c := &BigqueryController{Client: client}
	require.NoError(t, c.ApplyChannelDeletion(ctx, channel, operation, false))
	require.Equal(t, 1, deletes)
	require.Equal(t, 1, reads)
	require.NoError(t, c.ApplyChannelDeletion(ctx, channel, operation, true))
	require.Equal(t, 1, deletes)
	require.Equal(t, 2, reads)
}

// The retired raw archive table is never deleted from, but its absence gates
// both inspect and delete modes: only a table 404 inside a readable dataset
// lets the deletion step continue.
func TestCurrentArchiveDeletionRequiresRetiredRawTableAbsence(t *testing.T) {
	t.Parallel()
	const project = "demo-youtube-study-space-ci"
	const channel = "UCsynthetic0000000000001"
	const operation = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	tests := map[string]struct {
		datasetStatus, rawTableStatus int
		wantIs                        error
		wantAPIStatus                 int
		wantErr                       bool
	}{
		"absent raw table continues":              {datasetStatus: http.StatusOK, rawTableStatus: http.StatusNotFound},
		"reappeared raw table stops":              {datasetStatus: http.StatusOK, rawTableStatus: http.StatusOK, wantErr: true, wantIs: ErrRawLiveChatTableReappeared},
		"unverifiable raw table stops":            {datasetStatus: http.StatusOK, rawTableStatus: http.StatusForbidden, wantErr: true, wantIs: ErrRawLiveChatTableUnverified, wantAPIStatus: http.StatusForbidden},
		"missing dataset is not proof of absence": {datasetStatus: http.StatusNotFound, rawTableStatus: http.StatusNotFound, wantErr: true},
	}
	for name, tc := range tests {
		for _, inspect := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/inspect=%t", name, inspect), func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				var mu sync.Mutex
				jobs, rawTableReads := 0, 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					writeStatus := func(status int, body any) {
						w.WriteHeader(status)
						if status != http.StatusOK {
							body = map[string]any{"error": map[string]any{"code": status, "message": http.StatusText(status)}}
						}
						assert.NoError(t, json.NewEncoder(w).Encode(body))
					}
					mu.Lock()
					defer mu.Unlock()
					switch {
					case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/tables/"+LiveChatHistoryMainTableName):
						rawTableReads++
						writeStatus(tc.rawTableStatus, map[string]any{"tableReference": map[string]any{"tableId": LiveChatHistoryMainTableName}})
					case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/tables/"):
						writeStatus(http.StatusNotFound, nil)
					case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/datasets/"+DatasetName):
						writeStatus(tc.datasetStatus, map[string]any{"location": "US"})
					case r.Method == http.MethodPost && (strings.HasSuffix(r.URL.Path, "/jobs") || strings.HasSuffix(r.URL.Path, "/queries")):
						jobs++
						writeStatus(http.StatusInternalServerError, nil)
					default:
						t.Errorf("unexpected synthetic SDK request: %s %s", r.Method, r.URL.Path)
						w.WriteHeader(http.StatusInternalServerError)
					}
				}))
				defer server.Close()
				client, err := bigquery.NewClient(ctx, project, option.WithEndpoint(server.URL), option.WithoutAuthentication())
				require.NoError(t, err)
				defer client.Close() //nolint:errcheck // Synthetic client.

				err = (&BigqueryController{Client: client}).ApplyChannelDeletion(ctx, channel, operation, inspect)
				mu.Lock()
				defer mu.Unlock()
				require.Zero(t, jobs, "no BigQuery job may run when every current table is absent or the raw gate fails")
				if !tc.wantErr {
					require.NoError(t, err)
					require.Equal(t, 1, rawTableReads)
					return
				}
				require.Error(t, err)
				if tc.wantIs != nil {
					require.ErrorIs(t, err, tc.wantIs)
				}
				if tc.wantIs == ErrRawLiveChatTableReappeared {
					require.ErrorContains(t, err, "reappeared")
				}
				if tc.wantAPIStatus != 0 {
					var apiErr *googleapi.Error
					require.ErrorAs(t, err, &apiErr)
					require.Equal(t, tc.wantAPIStatus, apiErr.Code)
				}
				if tc.datasetStatus != http.StatusOK {
					require.Zero(t, rawTableReads, "a table 404 is not proof of absence until the dataset is readable")
					require.NotErrorIs(t, err, ErrRawLiveChatTableReappeared)
					require.NotErrorIs(t, err, ErrRawLiveChatTableUnverified)
				}
			})
		}
	}
}

const (
	retryTestChannel = "UCsynthetic0000000000001"
	retryTestPrefix  = "mypage_delete_cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc_"
	retryTestBaseID  = retryTestPrefix + "user_activity_history"
)

// deletionJobServer keeps jobs across calls like BigQuery: an ID is never reusable,
// and reading the results of a failed job returns an HTTP error with the job's reason.
type deletionJobServer struct {
	t          *testing.T
	mu         sync.Mutex
	tables     []string
	outcomes   []string // Per created job: "ok", "running", or a failure reason.
	ids        []string // Created jobs in order.
	sent       []string // IDs of every jobs.insert request, including refused ones.
	lookups    []string // IDs of every jobs.get request.
	jobs       map[string]map[string]any
	loseAck    bool   // Answers 503 to the next jobs.insert that creates a job.
	sendStatus int    // Non-zero makes jobs.insert fail without creating a job.
	getStatus  int    // Non-zero makes jobs.get fail.
	remaining  string // Reread row count.
	dieAt      string // Request that cancels the caller: "send", "relookup", or "wait".
	cancel     func()
}

func jobState(outcome string) map[string]any {
	switch outcome {
	case "ok":
		return map[string]any{"state": "DONE"}
	case "running":
		return map[string]any{"state": "RUNNING"}
	}
	return map[string]any{"state": "DONE", "errorResult": map[string]any{"reason": outcome, "message": "failed for " + retryTestChannel}}
}

func (s *deletionJobServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	reply := func(code int, body any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(body) //nolint:errcheck // A cancelled client may be gone.
	}
	fail := func(code int, reason string) {
		message := "failed for " + retryTestChannel
		reply(code, map[string]any{"error": map[string]any{"code": code, "message": message, "errors": []any{map[string]any{"reason": reason, "message": message}}}})
	}
	die := func(at string) {
		if s.dieAt == at {
			s.cancel()
		}
	}
	id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	switch {
	case strings.Contains(r.URL.Path, "/tables/"):
		if !slices.Contains(s.tables, id) {
			fail(http.StatusNotFound, "notFound")
			return
		}
		reply(http.StatusOK, map[string]any{"schema": map[string]any{"fields": []any{map[string]any{"name": "user_id", "type": "STRING"}}}})
	case strings.Contains(r.URL.Path, "/datasets/"):
		reply(http.StatusOK, map[string]any{"location": "US"})
	case id == "jobs":
		if s.sendStatus != 0 {
			fail(s.sendStatus, "synthetic")
			return
		}
		var job map[string]any
		assert.NoError(s.t, json.NewDecoder(r.Body).Decode(&job))
		id = job["jobReference"].(map[string]any)["jobId"].(string) //nolint:errcheck // A malformed request must fail the test.
		s.sent = append(s.sent, id)
		if s.jobs[id] != nil {
			fail(http.StatusConflict, "duplicate")
			return
		}
		if !assert.Less(s.t, len(s.ids), len(s.outcomes), "unexpected job") {
			fail(http.StatusBadRequest, "synthetic")
			return
		}
		job["status"] = jobState(s.outcomes[len(s.ids)])
		s.jobs[id] = job
		s.ids = append(s.ids, id)
		die("send")
		if s.loseAck {
			s.loseAck = false
			fail(http.StatusServiceUnavailable, "synthetic")
			return
		}
		reply(http.StatusOK, job)
	case strings.Contains(r.URL.Path, "/jobs/"):
		s.lookups = append(s.lookups, id)
		if len(s.lookups) > 1 {
			die("relookup")
		}
		if s.getStatus != 0 {
			fail(s.getStatus, "synthetic")
			return
		}
		reply(http.StatusOK, s.jobs[id])
	case id == "queries":
		reply(http.StatusOK, map[string]any{"jobComplete": true, "totalRows": "1", "schema": map[string]any{"fields": []any{map[string]any{"name": "row_count", "type": "INTEGER"}}}, "rows": []any{map[string]any{"f": []any{map[string]any{"v": s.remaining}}}}})
	default: // jobs.getQueryResults
		die("wait")
		status, ok := s.jobs[id]["status"].(map[string]any)
		if !ok {
			fail(http.StatusNotFound, "notFound")
			return
		}
		if failure, failed := status["errorResult"].(map[string]any); failed {
			fail(http.StatusBadRequest, failure["reason"].(string)) //nolint:errcheck // Always set by jobState.
			return
		}
		reply(http.StatusOK, map[string]any{"jobComplete": status["state"] == "DONE"})
	}
}

// change edits the server state; a request abandoned by a cancelled call may still be running.
func (s *deletionJobServer) change(edit func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	edit()
}

func (s *deletionJobServer) read(list *[]string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(*list)
}

func (s *deletionJobServer) created() []string { return s.read(&s.ids) }

// The returned function uses a new client each time, as a restarted CLI does.
func startDeletionJobs(t *testing.T, outcomes ...string) (*deletionJobServer, func() error) {
	t.Helper()
	s := &deletionJobServer{t: t, tables: []string{UserActivityHistoryMainTableName}, outcomes: outcomes, jobs: map[string]map[string]any{}, remaining: "0"}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	return s, func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		s.change(func() { s.cancel = cancel })
		client, err := bigquery.NewClient(ctx, "demo", option.WithEndpoint(server.URL), option.WithoutAuthentication())
		require.NoError(t, err)
		defer client.Close() //nolint:errcheck // Synthetic client.
		return (&BigqueryController{Client: client}).ApplyChannelDeletion(ctx, retryTestChannel, strings.Repeat("c", 64), false)
	}
}

func TestChannelDeletionResendsAfterConfirmedFailure(t *testing.T) {
	t.Parallel()
	s, run := startDeletionJobs(t, "resourcesExceeded", "ok")
	require.EqualError(t, run(), "archive deletion incomplete")
	require.Equal(t, []string{retryTestBaseID}, s.created(), "one call sends one job")
	require.NoError(t, run())
	want := []string{retryTestBaseID, retryTestBaseID + "_attempt_2"}
	require.Equal(t, want, s.created())
	require.NoError(t, run(), "a succeeded job is reused")
	s.change(func() { s.remaining = "1" })
	require.EqualError(t, run(), "archive target remains")
	require.Equal(t, want, s.created())
}

// The SDK keeps polling a job that failed with one of its retryable reasons until the
// deadline, so the failure is only confirmed by the next call.
func TestChannelDeletionResendsAfterFailureHiddenByPolling(t *testing.T) {
	t.Parallel()
	s, run := startDeletionJobs(t, "backendError", "ok")
	s.change(func() { s.dieAt = "wait" })
	require.EqualError(t, run(), "archive deletion incomplete")
	require.Len(t, s.created(), 1)
	s.change(func() { s.dieAt = "" })
	require.NoError(t, run())
	require.Len(t, s.created(), 2)
}

func TestChannelDeletionResumesAtUnfinishedTable(t *testing.T) {
	t.Parallel()
	s, run := startDeletionJobs(t, "ok", "resourcesExceeded", "ok", "ok")
	s.change(func() {
		s.tables = []string{UserActivityHistoryMainTableName, OrderHistoryMainTableName, TemporaryTableName}
	})
	require.EqualError(t, run(), "archive deletion incomplete")
	require.NoError(t, run())
	require.Equal(t, []string{retryTestBaseID, retryTestPrefix + "order_history", retryTestPrefix + "order_history_attempt_2", retryTestPrefix + TemporaryTableName}, s.created())
}

func TestChannelDeletionNeverResendsRunningOrUnreadableJob(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		outcome   string
		getStatus int
		dieAt     string
		lookups   int
		wantErr   string
	}{
		"running":           {outcome: "running", dieAt: "wait", lookups: 1, wantErr: "archive deletion incomplete"},
		"lookup forbidden":  {outcome: "resourcesExceeded", getStatus: http.StatusForbidden, lookups: 1, wantErr: "archive deletion unavailable"},
		"lookup not found":  {outcome: "resourcesExceeded", getStatus: http.StatusNotFound, lookups: 1, wantErr: "archive deletion unavailable"},
		"lookup overloaded": {outcome: "resourcesExceeded", getStatus: http.StatusServiceUnavailable, dieAt: "relookup", lookups: 2, wantErr: "archive deletion unavailable"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, run := startDeletionJobs(t, tc.outcome, "ok")
			s.change(func() { s.getStatus, s.dieAt = tc.getStatus, tc.dieAt })
			require.Error(t, run())
			require.EqualError(t, run(), tc.wantErr)
			require.Equal(t, slices.Repeat([]string{retryTestBaseID}, tc.lookups), s.read(&s.lookups), "the SDK retries only an overloaded lookup")
			require.Equal(t, []string{retryTestBaseID}, s.created())

			s.change(func() {
				s.getStatus, s.dieAt = 0, ""
				s.jobs[retryTestBaseID]["status"] = jobState("resourcesExceeded")
			})
			require.NoError(t, run())
			require.Len(t, s.created(), 2)
		})
	}
}

func TestChannelDeletionStopsAtFailedJobOfAnotherTarget(t *testing.T) {
	t.Parallel()
	s, run := startDeletionJobs(t, "resourcesExceeded", "ok")
	require.Error(t, run())
	s.change(func() {
		query := s.jobs[retryTestBaseID]["configuration"].(map[string]any)["query"].(map[string]any)                                 //nolint:errcheck // Sent by the SDK.
		query["queryParameters"].([]any)[0].(map[string]any)["parameterValue"] = map[string]any{"value": "UCsynthetic0000000000002"} //nolint:errcheck // Sent by the SDK.
	})
	require.EqualError(t, run(), "archive job binding unavailable")
	require.Len(t, s.created(), 1)
}

func TestChannelDeletionResumesInterruptedAttempt(t *testing.T) {
	t.Parallel()
	s, run := startDeletionJobs(t, "resourcesExceeded", "running")
	require.Error(t, run())
	s.change(func() { s.dieAt = "send" })
	require.Error(t, run())
	require.Len(t, s.created(), 2)
	s.change(func() {
		s.jobs[retryTestBaseID+"_attempt_2"]["status"] = jobState("ok")
		s.dieAt = ""
	})
	require.NoError(t, run())
	require.Len(t, s.created(), 2)
}

// The SDK resends the same ID when the response to a created job is lost.
func TestChannelDeletionReconcilesLostInsertResponse(t *testing.T) {
	t.Parallel()
	for outcome, want := range map[string][]string{
		"ok":                {retryTestBaseID, retryTestBaseID},
		"resourcesExceeded": {retryTestBaseID, retryTestBaseID, retryTestBaseID + "_attempt_2"},
	} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			s, run := startDeletionJobs(t, outcome, "ok")
			s.change(func() { s.loseAck = true })
			require.NoError(t, run())
			require.Equal(t, want, s.read(&s.sent))
			require.Equal(t, want[1:], s.created())
		})
	}
}

func TestChannelDeletionStopsAtAttemptLimit(t *testing.T) {
	t.Parallel()
	outcomes := slices.Repeat([]string{"quotaExceeded"}, maxChannelDeletionAttempts+1)
	s, run := startDeletionJobs(t, outcomes...)
	s.change(func() { s.sendStatus = http.StatusForbidden })
	require.EqualError(t, run(), "archive deletion unavailable", "a refused request creates no job and uses no attempt")
	s.change(func() { s.sendStatus = 0 })
	for range maxChannelDeletionAttempts {
		require.EqualError(t, run(), "archive deletion incomplete")
	}
	for range 2 {
		require.EqualError(t, run(), "archive deletion attempts exhausted")
	}
	require.Len(t, s.created(), maxChannelDeletionAttempts)
}
