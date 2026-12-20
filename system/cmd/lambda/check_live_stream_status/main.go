package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/aws/aws-lambda-go/lambda"
	"google.golang.org/api/option"

	"app.modules/core/guardians"
	"app.modules/core/repository"
	"app.modules/core/utils"
	"app.modules/internal/awsruntime"
	"app.modules/internal/logging"
)

func init() {
	logging.InitLogger()
}

type CheckLiveStreamResponse struct {
	Result  string `json:"result"`
	Message string `json:"message"`
}

type liveStreamChecker interface {
	Check(ctx context.Context) guardians.CheckResult
	Report(ctx context.Context, result guardians.CheckResult)
	CloseFirestoreClient()
}

var (
	// Unit test で初期化失敗や timeout 分岐を差し替え検証できるようにしている。
	firestoreClientOptionCheck = awsruntime.FirestoreClientOption
	newLiveStreamChecker       = func(ctx context.Context, clientOption option.ClientOption) (liveStreamChecker, error) {
		controller, err := repository.NewFirestoreController(ctx, clientOption)
		if err != nil {
			return nil, fmt.Errorf("in NewFirestoreController(): %w", err)
		}
		checker, err := guardians.NewLiveStreamChecker(ctx, controller)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("in NewLiveStreamChecker(): %w", err), controller.FirestoreClient().Close())
		}
		return checker, nil
	}
)

func okResponse() CheckLiveStreamResponse {
	return CheckLiveStreamResponse{Result: awsruntime.OK, Message: ""}
}

// CheckLiveStream は配信の状態を1回確認し、異常の始まり・継続・復旧をオーナーに知らせる。
func CheckLiveStream(ctx context.Context) (CheckLiveStreamResponse, error) {
	slog.Info(utils.NameOf(CheckLiveStream))

	// Lambdaタイムアウトの5秒前にキャンセルされる派生コンテキストを作成
	gracefulCtx, cancel := awsruntime.CreateGracefulContext(ctx, awsruntime.DefaultGraceSeconds)
	defer cancel()

	clientOption, err := firestoreClientOptionCheck()
	if err != nil {
		slog.ErrorContext(ctx, "failed to get Firestore client option for check_live_stream_status",
			logging.ErrorClassAttrs("firestore_option_failed", err)...)
		return okResponse(), nil
	}

	checker, err := newLiveStreamChecker(gracefulCtx, clientOption)
	if err != nil {
		slog.ErrorContext(ctx, "failed to init LiveStreamChecker for check_live_stream_status",
			logging.ErrorClassAttrs("checker_init_failed", err)...)
		return okResponse(), nil
	}
	defer checker.CloseFirestoreClient()

	result := checker.Check(gracefulCtx)
	// 確認が時間切れになっても知らせられるよう、残しておいた猶予の時間で通知する。
	checker.Report(ctx, result)

	return okResponse(), nil
}

func main() {
	lambda.Start(CheckLiveStream)
}
