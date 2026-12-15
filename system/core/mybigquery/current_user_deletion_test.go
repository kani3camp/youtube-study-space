package mybigquery

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
