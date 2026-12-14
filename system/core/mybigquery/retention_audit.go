package mybigquery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"cloud.google.com/go/bigquery"
	"google.golang.org/api/googleapi"
)

// ErrRawLiveChatTableReappeared means the retired raw archive table
// firestore_export.live-chat-history exists again. Its rows must be handled
// through the owner Runbook after the writer is found; callers must not treat
// the retirement invariant as satisfied.
var ErrRawLiveChatTableReappeared = errors.New("retired BigQuery raw live chat table firestore_export.live-chat-history reappeared")

// ErrRawLiveChatTableUnverified means the absence of the retired raw archive
// table could not be confirmed (for example, tables.get returned 403). Only a
// table 404 inside a readable dataset proves absence.
var ErrRawLiveChatTableUnverified = errors.New("retired BigQuery raw live chat table absence unverified")

// requireRawLiveChatTableAbsent confirms that the retired raw archive table is
// absent from dataset. The caller must have read the dataset metadata first,
// because tables.get also answers 404 for a missing dataset or project.
// A present table wraps ErrRawLiveChatTableReappeared; any other metadata
// failure wraps ErrRawLiveChatTableUnverified together with the cause.
func requireRawLiveChatTableAbsent(ctx context.Context, dataset *bigquery.Dataset) error {
	_, err := dataset.Table(LiveChatHistoryMainTableName).Metadata(ctx)
	if err == nil {
		return ErrRawLiveChatTableReappeared
	}
	var apiErr *googleapi.Error
	if errors.As(err, &apiErr) && apiErr.Code == http.StatusNotFound {
		return nil
	}
	return fmt.Errorf("%w: read %s.%s metadata: %w", ErrRawLiveChatTableUnverified, DatasetName, LiveChatHistoryMainTableName, err)
}

type RawLiveChatRetentionAudit struct {
	// TableExists is false once the retired raw archive table is absent. The
	// row counts are then zero because no raw rows can exist in BigQuery.
	TableExists         bool   `json:"table_exists"`
	TotalRows           int64  `json:"total_rows"`
	RowsOlderThanCutoff int64  `json:"rows_older_than_cutoff"`
	UndatedRows         int64  `json:"undated_rows"`
	OldestPublishedAt   string `json:"oldest_published_at,omitempty"`
	NewestPublishedAt   string `json:"newest_published_at,omitempty"`
}

type rawLiveChatRetentionAuditRow struct {
	TotalRows           int64  `bigquery:"total_rows"`
	RowsOlderThanCutoff int64  `bigquery:"rows_older_than_cutoff"`
	UndatedRows         int64  `bigquery:"undated_rows"`
	OldestPublishedAt   string `bigquery:"oldest_published_at"`
	NewestPublishedAt   string `bigquery:"newest_published_at"`
}

// InspectRawLiveChatRetention reports the current age distribution of raw
// live-chat rows without modifying the table. A missing table in an existing
// dataset is reported as TableExists=false instead of an error, so the
// read-only audit keeps working after the raw archive table has been retired.
// Once the table metadata is readable the table is known to exist: if the row
// aggregation then fails (for example, a recreated table without
// published_at), the returned audit still has TableExists=true and the error
// wraps ErrRawLiveChatTableReappeared.
func (c *BigqueryController) InspectRawLiveChatRetention(
	ctx context.Context,
	cutoff time.Time,
) (RawLiveChatRetentionAudit, error) {
	tableIdentifier := fmt.Sprintf(
		"`%s.%s.%s`",
		c.Client.Project(),
		DatasetName,
		LiveChatHistoryMainTableName,
	)
	// tables.get also answers 404 when the dataset or project is wrong, so the
	// shared dataset must be readable before a table 404 can mean "retired".
	dataset := c.Client.Dataset(DatasetName)
	if _, err := dataset.Metadata(ctx); err != nil {
		return RawLiveChatRetentionAudit{}, fmt.Errorf("read %s dataset metadata: %w", DatasetName, err)
	}
	switch err := requireRawLiveChatTableAbsent(ctx, dataset); {
	case err == nil:
		return RawLiveChatRetentionAudit{}, nil
	case !errors.Is(err, ErrRawLiveChatTableReappeared):
		return RawLiveChatRetentionAudit{}, err
	}
	present := RawLiveChatRetentionAudit{TableExists: true}

	query := c.Client.Query(fmt.Sprintf(`
SELECT
  COUNT(*) AS total_rows,
  COUNTIF(published_at < @cutoff) AS rows_older_than_cutoff,
  COUNTIF(published_at IS NULL) AS undated_rows,
  COALESCE(FORMAT_TIMESTAMP('%%Y-%%m-%%dT%%H:%%M:%%SZ', MIN(published_at)), '') AS oldest_published_at,
  COALESCE(FORMAT_TIMESTAMP('%%Y-%%m-%%dT%%H:%%M:%%SZ', MAX(published_at)), '') AS newest_published_at
FROM %s
`, tableIdentifier))
	query.Location = c.WorkingRegion
	query.Parameters = []bigquery.QueryParameter{{Name: "cutoff", Value: cutoff}}

	iterator, err := query.Read(ctx)
	if err != nil {
		return present, fmt.Errorf("%w: read raw live chat retention audit: %w", ErrRawLiveChatTableReappeared, err)
	}

	var row rawLiveChatRetentionAuditRow
	if err := iterator.Next(&row); err != nil {
		return present, fmt.Errorf("%w: read raw live chat retention audit row: %w", ErrRawLiveChatTableReappeared, err)
	}

	return RawLiveChatRetentionAudit{
		TableExists:         true,
		TotalRows:           row.TotalRows,
		RowsOlderThanCutoff: row.RowsOlderThanCutoff,
		UndatedRows:         row.UndatedRows,
		OldestPublishedAt:   row.OldestPublishedAt,
		NewestPublishedAt:   row.NewestPublishedAt,
	}, nil
}
