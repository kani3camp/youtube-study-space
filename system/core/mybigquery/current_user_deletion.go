package mybigquery

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"cloud.google.com/go/bigquery"
	"google.golang.org/api/googleapi"

	"app.modules/core/serviceaccess"
)

// maxChannelDeletionAttempts bounds the DELETE jobs ever created for one operation and table.
const maxChannelDeletionAttempts = 5

type countRow struct {
	RowCount int64 `bigquery:"row_count"`
}

// ApplyChannelDeletion handles only the current fixed primary archive tables.
// The retired raw archive table is never a DELETE target; instead both inspect
// and delete modes first require it to be absent, so a reappeared table (or an
// unverifiable absence) stops the step before it can be recorded as complete.
// Export snapshots, backups and other copies require the separate owner Runbook gate.
// Stable job IDs reconcile a lost DML acknowledgement without inventing completion.
func (c *BigqueryController) ApplyChannelDeletion(ctx context.Context, channel, operation string, inspect bool) error {
	if c == nil || c.Client == nil || !serviceaccess.ValidChannel(channel) || len(operation) != 64 {
		return errors.New("channel deletion unavailable")
	}
	dataset := c.Client.Dataset(DatasetName)
	metadata, err := dataset.Metadata(ctx)
	if err != nil || metadata.Location == "" {
		return errors.New("archive inventory unavailable")
	}
	if err := requireRawLiveChatTableAbsent(ctx, dataset); err != nil {
		return fmt.Errorf("verify retired raw archive absence: %w", err)
	}
	for _, table := range []struct{ name, field string }{
		{UserActivityHistoryMainTableName, "user_id"}, {OrderHistoryMainTableName, "user_id"}, {TemporaryTableName, "user_id"},
	} {
		schema, err := dataset.Table(table.name).Metadata(ctx)
		var api *googleapi.Error
		if errors.As(err, &api) && api.Code == 404 {
			continue
		}
		if err != nil {
			return errors.New("archive table inventory unavailable")
		}
		found := false
		for _, f := range schema.Schema {
			if f.Name == table.field && f.Type == bigquery.StringFieldType && !f.Repeated {
				found = true
			}
		}
		if !found {
			return errors.New("archive ownership field unavailable")
		}
		if !inspect {
			sql, err := TargetDeletionSQL(c.Client.Project(), DatasetName, table.name, table.field)
			if err != nil {
				return err
			}
			baseJobID := "mypage_delete_" + operation + "_" + strings.ReplaceAll(table.name, "-", "_")
			if err := c.runChannelDeletion(ctx, sql, channel, metadata.Location, baseJobID); err != nil {
				return err
			}
		}
		q := c.Client.Query(fmt.Sprintf("SELECT COUNT(*) AS row_count FROM `%s.%s.%s` WHERE %s = @channel", c.Client.Project(), DatasetName, table.name, table.field))
		q.Location = metadata.Location
		q.Parameters = []bigquery.QueryParameter{{Name: "channel", Value: channel}}
		rows, err := q.Read(ctx)
		if err != nil {
			return errors.New("archive reread unavailable")
		}
		var row countRow
		if rows.Next(&row) != nil || row.RowCount != 0 {
			return errors.New("archive target remains")
		}
	}
	return nil
}

// runChannelDeletion returns nil only when a DELETE job bound to this channel succeeded.
// BigQuery never reuses a job ID, so each resend needs its own numbered ID; walking them in
// order from the first recovers the state after a crash without storing the number. Only a job
// read back as done and failed lets the walk advance: DONE is final and a failed DELETE changes
// no rows, while a running or unreadable job may still take effect. A failure seen while waiting
// ends the call and leaves the resend to the next one, so a persistent cause does not use up all
// attempts at once. Only a lost insert response can advance the walk within a call: the SDK then
// resends the same ID, gets 409, and the job may already read back as failed.
func (c *BigqueryController) runChannelDeletion(ctx context.Context, sql, channel, location, baseJobID string) error {
	for attempt := 1; attempt <= maxChannelDeletionAttempts; attempt++ {
		q := c.Client.Query(sql)
		q.Location = location
		q.Parameters = []bigquery.QueryParameter{{Name: "channel", Value: channel}}
		q.JobID = baseJobID
		if attempt > 1 {
			q.JobID = fmt.Sprintf("%s_attempt_%d", baseJobID, attempt)
		}
		job, err := q.Run(ctx)
		var api *googleapi.Error
		if errors.As(err, &api) && api.Code == 409 {
			job, err = c.Client.JobFromIDLocation(ctx, q.JobID, location)
			if err == nil {
				config, configErr := job.Config()
				query, ok := config.(*bigquery.QueryConfig)
				if configErr != nil || !ok || query.Q != sql || query.UseLegacySQL || len(query.Parameters) != 1 || query.Parameters[0].Name != "channel" || query.Parameters[0].Value != channel {
					return errors.New("archive job binding unavailable")
				}
				if status := job.LastStatus(); status != nil && status.Done() && status.Err() != nil {
					continue
				}
			}
		}
		if err != nil {
			return errors.New("archive deletion unavailable")
		}
		result, err := job.Wait(ctx)
		if err != nil || result.Err() != nil {
			return errors.New("archive deletion incomplete")
		}
		return nil
	}
	return errors.New("archive deletion attempts exhausted")
}
