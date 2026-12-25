package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"

	"app.modules/core/timeutil"
	"app.modules/core/workspaceapp"
	"app.modules/internal/awsruntime"
	"app.modules/internal/logging"

	"google.golang.org/api/option"
)

func main() {
	logging.InitLogger()

	ctx := context.Background()

	clientOption, err := awsruntime.FirestoreClientOption()
	if err != nil {
		slog.Error("failed to get Firestore client option", logging.ErrorClassAttrs("firestore_option_failed", err)...)
		os.Exit(1)
	}

	app, err := workspaceapp.NewWorkspaceAppWithoutMenu(ctx, clientOption)
	if err != nil {
		slog.Error("failed to init WorkspaceApp", logging.ErrorClassAttrs("workspace_init_failed", err)...)
		os.Exit(1)
	}
	defer app.CloseFirestoreClient()

	if os.Getenv("BATCH_PROGRESS_LOG_ONLY") == "true" {
		app.LogOwnerMessages()
	}

	job := os.Getenv("JOB")
	if job == "" {
		job = "all"
	}
	app.MessageToOwner(ctx, "daily-batch started. JOB="+job)

	var runErr error
	switch job {
	case "all":
		runErr = runAll(ctx, app, clientOption)
	case "reset-daily-total":
		if err := doResetDailyTotal(ctx, app); err != nil {
			runErr = fmt.Errorf("reset-daily-total: %w", err)
		}
	case "update-rp":
		if err := doUpdateRP(ctx, app); err != nil {
			runErr = fmt.Errorf("update-rp: %w", err)
		}
	case "transfer-bq":
		if err := doTransferBQ(ctx, app, clientOption); err != nil {
			runErr = fmt.Errorf("transfer-bq: %w", err)
		}
	default:
		runErr = fmt.Errorf("unknown job: %s", job)
	}

	if runErr != nil {
		app.MessageToOwnerWithError(ctx, "daily-batch failed", runErr)
		os.Exit(1)
	}

	app.MessageToOwner(ctx, "daily-batch finished. JOB="+job)
}

func runAll(ctx context.Context, app *workspaceapp.WorkspaceApp, clientOption option.ClientOption) error {
	if err := doResetDailyTotal(ctx, app); err != nil {
		return fmt.Errorf("reset-daily-total: %w", err)
	}
	if err := doUpdateRP(ctx, app); err != nil {
		return fmt.Errorf("update-rp: %w", err)
	}
	if err := doTransferBQ(ctx, app, clientOption); err != nil {
		return fmt.Errorf("transfer-bq: %w", err)
	}
	return nil
}

func doResetDailyTotal(ctx context.Context, app *workspaceapp.WorkspaceApp) error {
	count, err := app.ResetDailyTotalStudyTime(ctx)
	if err != nil {
		return fmt.Errorf("ResetDailyTotalStudyTime: %w", err)
	}
	app.MessageToOwner(ctx, "reset-daily-total finished. reset_count="+strconv.Itoa(count))
	return nil
}

// doUpdateRP は日次の利用者の連続状態の更新を行う。ジョブ名 `update-rp` は Step Functions
// （aws-cdk の日次バッチ）が直接指定しているため、中身が変わっても名前は変えない。
func doUpdateRP(ctx context.Context, app *workspaceapp.WorkspaceApp) error {
	userIDs, err := app.GetUserIDsToProcessRP(ctx)
	if err != nil {
		return fmt.Errorf("GetUserIDsToProcessRP: %w", err)
	}
	jstNow := timeutil.JstNow()

	var success, failed int
	for _, userID := range userIDs {
		if err := app.UpdateUserRP(ctx, userID, jstNow); err != nil {
			failed++
			app.MessageToOwnerWithError(ctx, "failed UpdateUserRP: "+userID, err)
			continue
		}
		success++
	}
	app.MessageToOwner(ctx, "update-rp finished. success="+strconv.Itoa(success)+", failed="+strconv.Itoa(failed)+", total="+strconv.Itoa(len(userIDs)))
	if failed > 0 {
		return fmt.Errorf("UpdateUserRP failed for %d out of %d users", failed, len(userIDs))
	}
	return nil
}

func doTransferBQ(ctx context.Context, app *workspaceapp.WorkspaceApp, clientOption option.ClientOption) error {
	if err := app.BackupCollectionHistoryFromGcsToBigquery(ctx, clientOption); err != nil {
		return fmt.Errorf("BackupCollectionHistoryFromGcsToBigquery: %w", err)
	}
	app.MessageToOwner(ctx, "transfer-bq finished.")
	return nil
}
