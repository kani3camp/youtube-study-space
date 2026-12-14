package mybigquery

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/bigquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

// rawAuditServer answers BigQuery dataset/table metadata with the given status
// codes and returns one synthetic audit row for queries.
func rawAuditServer(t *testing.T, datasetStatus, tableStatus, queryStatus int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeStatus := func(status int, body any) {
			w.WriteHeader(status)
			if status != http.StatusOK {
				body = map[string]any{"error": map[string]any{"code": status, "message": http.StatusText(status)}}
			}
			assert.NoError(t, json.NewEncoder(w).Encode(body))
		}
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/tables/"+LiveChatHistoryMainTableName):
			writeStatus(tableStatus, map[string]any{"tableReference": map[string]any{"tableId": LiveChatHistoryMainTableName}})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/datasets/"+DatasetName):
			writeStatus(datasetStatus, map[string]any{"location": "US"})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/queries"):
			writeStatus(queryStatus, map[string]any{
				"jobComplete": true,
				"totalRows":   "1",
				"schema": map[string]any{"fields": []any{
					map[string]any{"name": "total_rows", "type": "INTEGER"},
					map[string]any{"name": "rows_older_than_cutoff", "type": "INTEGER"},
					map[string]any{"name": "undated_rows", "type": "INTEGER"},
					map[string]any{"name": "oldest_published_at", "type": "STRING"},
					map[string]any{"name": "newest_published_at", "type": "STRING"},
				}},
				"rows": []any{map[string]any{"f": []any{
					map[string]any{"v": "3"},
					map[string]any{"v": "2"},
					map[string]any{"v": "0"},
					map[string]any{"v": "2026-01-01T00:00:00Z"},
					map[string]any{"v": "2026-02-01T00:00:00Z"},
				}}},
			})
		default:
			t.Errorf("unexpected synthetic SDK request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
}

func TestInspectRawLiveChatRetention(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		datasetStatus, tableStatus, queryStatus int
		want                                    RawLiveChatRetentionAudit
		wantErr                                 bool
		wantIs                                  error
		wantNotIs                               []error
		wantAPIStatus                           int
	}{
		"retired table in existing dataset": {
			datasetStatus: http.StatusOK, tableStatus: http.StatusNotFound,
			want: RawLiveChatRetentionAudit{},
		},
		"missing dataset is an error": {
			datasetStatus: http.StatusNotFound, tableStatus: http.StatusNotFound,
			wantErr: true, wantAPIStatus: http.StatusNotFound,
			wantNotIs: []error{ErrRawLiveChatTableUnverified, ErrRawLiveChatTableReappeared},
		},
		"table metadata failure is an error": {
			datasetStatus: http.StatusOK, tableStatus: http.StatusForbidden,
			wantErr: true, wantIs: ErrRawLiveChatTableUnverified, wantAPIStatus: http.StatusForbidden,
		},
		"reappeared table stays reported when the row aggregation fails": {
			datasetStatus: http.StatusOK, tableStatus: http.StatusOK, queryStatus: http.StatusBadRequest,
			want:    RawLiveChatRetentionAudit{TableExists: true},
			wantErr: true, wantIs: ErrRawLiveChatTableReappeared, wantAPIStatus: http.StatusBadRequest,
		},
		"reappeared table is reported with its rows": {
			datasetStatus: http.StatusOK, tableStatus: http.StatusOK,
			want: RawLiveChatRetentionAudit{
				TableExists:         true,
				TotalRows:           3,
				RowsOlderThanCutoff: 2,
				OldestPublishedAt:   "2026-01-01T00:00:00Z",
				NewestPublishedAt:   "2026-02-01T00:00:00Z",
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			queryStatus := tc.queryStatus
			if queryStatus == 0 {
				queryStatus = http.StatusOK
			}
			server := rawAuditServer(t, tc.datasetStatus, tc.tableStatus, queryStatus)
			defer server.Close()
			client, err := bigquery.NewClient(ctx, "demo-youtube-study-space-ci", option.WithEndpoint(server.URL), option.WithoutAuthentication())
			require.NoError(t, err)
			defer client.Close() //nolint:errcheck // Synthetic client.

			got, err := (&BigqueryController{Client: client}).InspectRawLiveChatRetention(ctx, time.Date(2026, time.January, 15, 0, 0, 0, 0, time.UTC))
			if tc.wantErr {
				require.Error(t, err)
				if tc.wantIs != nil {
					require.ErrorIs(t, err, tc.wantIs)
				}
				for _, notIs := range tc.wantNotIs {
					require.NotErrorIs(t, err, notIs)
				}
				if tc.wantAPIStatus != 0 {
					var apiErr *googleapi.Error
					require.ErrorAs(t, err, &apiErr)
					require.Equal(t, tc.wantAPIStatus, apiErr.Code)
				}
				require.Equal(t, tc.want, got)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
