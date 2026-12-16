package main

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"github.com/aws/aws-lambda-go/lambda"
	"google.golang.org/api/option"

	"app.modules/core/utils"
	"app.modules/core/workspaceapp"
	"app.modules/internal/awsruntime"
	"app.modules/internal/logging"
)

func init() {
	logging.InitLogger()
}

type updateWorkNameTrendApp interface {
	UpdateWorkNameTrend(ctx context.Context, apiKey string) error
	CloseFirestoreClient()
}

var (
	// Unit test で初期化失敗や timeout 分岐を差し替え検証できるようにしている。
	secretFieldFromSecretsManager = awsruntime.SecretFieldFromSecretsManager
	firestoreClientOptionTrend    = awsruntime.FirestoreClientOption
	newTrendWorkspaceApp          = func(ctx context.Context, isTest bool, clientOption option.ClientOption) (updateWorkNameTrendApp, error) {
		return workspaceapp.NewWorkspaceApp(ctx, isTest, clientOption)
	}
)

func UpdateWorkNameTrend(ctx context.Context) error {
	slog.Info(utils.NameOf(UpdateWorkNameTrend))

	// Lambdaタイムアウトの5秒前にキャンセルされる派生コンテキストを作成
	gracefulCtx, cancel := awsruntime.CreateGracefulContext(ctx, awsruntime.DefaultGraceSeconds)
	defer cancel()

	secretName := os.Getenv("SECRET_NAME")
	if secretName == "" {
		slog.ErrorContext(ctx, "環境変数 SECRET_NAME を設定してください")
		return nil
	}

	apiKey, err := secretFieldFromSecretsManager(gracefulCtx, secretName, "OPENAI_API_KEY")
	if err != nil {
		slog.ErrorContext(ctx, "failed to get OPENAI API key from Secrets Manager",
			logging.ErrorClassAttrs("secret_fetch_failed", err)...,
		)
		return nil
	}

	clientOption, err := firestoreClientOptionTrend()
	if err != nil {
		slog.ErrorContext(ctx, "failed to get Firestore client option",
			logging.ErrorClassAttrs("firestore_option_failed", err)...,
		)
		return nil
	}

	app, err := newTrendWorkspaceApp(gracefulCtx, false, clientOption)
	if err != nil {
		slog.ErrorContext(ctx, "failed to get WorkspaceApp",
			logging.ErrorClassAttrs("workspace_init_failed", err)...,
		)
		return nil
	}
	defer app.CloseFirestoreClient()

	if err := app.UpdateWorkNameTrend(gracefulCtx, apiKey); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			slog.ErrorContext(ctx, "timeout warning in update_work_name_trend during UpdateWorkNameTrend", "error_class", "deadline_exceeded")
			return nil
		}
		attrs := logging.ErrorClassAttrs("trend_update_failed", err)
		var trendRespErr *workspaceapp.WorkNameTrendResponseError
		if errors.As(err, &trendRespErr) {
			attrs = append(attrs, trendRespErr.LogAttrs()...)
		}
		slog.ErrorContext(ctx, "failed to update work name trends", attrs...)
		return nil
	}

	slog.Info(utils.NameOf(UpdateWorkNameTrend) + " finished")

	return nil
}

func main() {
	lambda.Start(UpdateWorkNameTrend)
}
