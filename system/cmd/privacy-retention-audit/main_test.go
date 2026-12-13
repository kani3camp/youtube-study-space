package main

import (
	"strings"
	"testing"

	"cloud.google.com/go/storage"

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
