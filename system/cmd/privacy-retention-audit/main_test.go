package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"

	"app.modules/core/mybigquery"
)

func TestAuditWarningsReportsReappearedRawBigQueryTable(t *testing.T) {
	t.Parallel()

	retired := report{
		Config: configAudit{ConfiguredHistoryRetentionDays: 5},
		GCS:    gcsAudit{LifecycleRules: []storage.LifecycleRule{{}}},
	}
	for _, warning := range auditWarnings(retired) {
		if strings.Contains(warning, "BigQuery raw live chat table") {
			t.Fatalf("auditWarnings() reported the retired table while it is absent: %q", warning)
		}
	}

	reappeared := retired
	reappeared.BigQuery = mybigquery.RawLiveChatRetentionAudit{TableExists: true, TotalRows: 4}
	var found bool
	for _, warning := range auditWarnings(reappeared) {
		if strings.Contains(warning, "BigQuery raw live chat table exists again with 4 rows") {
			found = true
		}
	}
	if !found {
		t.Fatalf("auditWarnings() = %q, want a reappeared-table warning", auditWarnings(reappeared))
	}
}

const syntheticBucket = "synthetic-export-bucket"

// gcsAuditServer answers the bucket attributes request with attrsStatus and
// every object listing with one empty page. It counts the listing requests.
func gcsAuditServer(t *testing.T, attrsStatus int) (*httptest.Server, func() int) {
	t.Helper()
	var mu sync.Mutex
	listings := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/b/"+syntheticBucket+"/o"):
			mu.Lock()
			listings++
			mu.Unlock()
			assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"kind": "storage#objects"}))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/b/"+syntheticBucket):
			w.WriteHeader(attrsStatus)
			if attrsStatus != http.StatusOK {
				assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": attrsStatus, "message": http.StatusText(attrsStatus)}}))
				return
			}
			assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"name": syntheticBucket, "location": "US"}))
		default:
			t.Errorf("unexpected synthetic GCS request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	return server, func() int {
		mu.Lock()
		defer mu.Unlock()
		return listings
	}
}

func containsWarning(warnings []string, fragment string) bool {
	for _, warning := range warnings {
		if strings.Contains(warning, fragment) {
			return true
		}
	}
	return false
}

// The soft-deleted count is only a proof of absence when the listing actually
// completed; an unreadable bucket must never look like "0 objects, no error".
func TestInspectGCSFailsClosedWhenObjectListingDoesNotRun(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		bucket      string
		attrsStatus int
		wantReason  string
	}{
		"empty bucket name":           {bucket: "", attrsStatus: http.StatusOK, wantReason: "bucket name is empty"},
		"forbidden bucket attributes": {bucket: syntheticBucket, attrsStatus: http.StatusForbidden, wantReason: "read bucket attributes"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			server, listings := gcsAuditServer(t, tc.attrsStatus)
			defer server.Close()

			audit := inspectGCS(ctx, tc.bucket, time.Now(), option.WithEndpoint(server.URL+"/storage/v1/"), option.WithoutAuthentication())

			require.Contains(t, audit.AttributesInspectionError, tc.wantReason)
			require.Zero(t, listings(), "object listing must not run without readable bucket attributes")
			require.False(t, audit.Objects.LiveListingComplete)
			require.False(t, audit.Objects.SoftDeletedListingComplete)
			require.NotEmpty(t, audit.Objects.LiveListError)
			require.Contains(t, audit.Objects.SoftDeletedListError, tc.wantReason)

			warnings := auditWarnings(report{GCS: audit})
			require.True(t, containsWarning(warnings, "bucket attributes could not be inspected"), "warnings = %q", warnings)
			require.True(t, containsWarning(warnings, "object inventory was only partially available"), "warnings = %q", warnings)
		})
	}
}

func TestInspectGCSMarksCompletedEmptyListingsAsComplete(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, listings := gcsAuditServer(t, http.StatusOK)
	defer server.Close()

	audit := inspectGCS(ctx, syntheticBucket, time.Now(), option.WithEndpoint(server.URL+"/storage/v1/"), option.WithoutAuthentication())

	require.Empty(t, audit.AttributesInspectionError)
	require.Equal(t, 2, listings())
	require.True(t, audit.Objects.LiveListingComplete)
	require.True(t, audit.Objects.SoftDeletedListingComplete)
	require.Empty(t, audit.Objects.SoftDeletedListError)
	require.Zero(t, audit.Objects.SoftDeletedObjectCount)
	require.False(t, containsWarning(auditWarnings(report{GCS: audit}), "partially available"))
}
