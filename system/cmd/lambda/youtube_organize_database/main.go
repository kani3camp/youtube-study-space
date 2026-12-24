package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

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

type organizeDatabaseApp interface {
	LogReplyFailures()
	OrganizeDB(ctx context.Context, isMemberRoom bool) error
	PostOrganizeReplies(ctx context.Context)
	OrganizeDBDeleteExpiredSeatLimits(ctx context.Context, isMemberRoom bool) error
	MessageToOwnerWithError(ctx context.Context, message string, err error)
	CloseFirestoreClient()
}

type OrganizeDatabaseResponse struct {
	Result  string `json:"result"`
	Message string `json:"message"`
}

var (
	// Unit test で初期化失敗や timeout 分岐を差し替え検証できるようにしている。
	firestoreClientOption = awsruntime.FirestoreClientOption
	newWorkspaceApp       = func(ctx context.Context, isTest bool, clientOption option.ClientOption) (organizeDatabaseApp, error) {
		return workspaceapp.NewWorkspaceApp(ctx, isTest, clientOption)
	}

	// ownerMessageTimeout はオーナーへの直接の通知1件の期限。通知はルームごとに1件までなので、
	// 2件とも期限まで待っても、Lambda のタイムアウト前に残す時間（awsruntime.DefaultGraceSeconds）に収まる。
	ownerMessageTimeout = 2 * time.Second
)

func okResponse() OrganizeDatabaseResponse {
	return OrganizeDatabaseResponse{Result: awsruntime.OK, Message: ""}
}

// OrganizeDatabase は、両方のルームの自動退室・作業再開を終えてから、その案内をチャットに投稿し、期限切れの着席制限を掃除する。
//
// 失敗や時間切れは ERROR ログで知らせ（error_log_notify_discord が Discord に送る）、戻り値ではエラーを返さない。
// EventBridge からの非同期呼び出しでエラーを返すと、Lambda が既定で2回まで再実行し、次の分の実行と重なって通知も増えるため。
// CDK でルールのターゲットに指定している retryAttempts は Lambda への配達の再試行だけに効き、この再実行は止めない。
func OrganizeDatabase(ctx context.Context) (OrganizeDatabaseResponse, error) {
	slog.Info(utils.NameOf(OrganizeDatabase))

	// Lambdaタイムアウトの5秒前にキャンセルされる派生コンテキストを作成
	gracefulCtx, cancel := awsruntime.CreateGracefulContext(ctx, awsruntime.DefaultGraceSeconds)
	defer cancel()

	clientOption, err := firestoreClientOption()
	if err != nil {
		slog.ErrorContext(ctx, "failed to get Firestore client option",
			logging.ErrorClassAttrs("firestore_option_failed", err)...,
		)
		return okResponse(), nil
	}

	app, err := newWorkspaceApp(gracefulCtx, false, clientOption)
	if err != nil {
		slog.ErrorContext(ctx, "failed to get WorkspaceApp",
			logging.ErrorClassAttrs("workspace_init_failed", err)...,
		)
		return okResponse(), nil
	}
	defer app.CloseFirestoreClient()

	app.LogReplyFailures()
	utils.LogSeatAppearanceWriterCapability(gracefulCtx)

	// Discord の応答待ちで席の処理を遅らせないよう、直接の通知は最後にまとめて送る。
	// 掃除は gracefulCtx で止まるので、先に行っても通知の時間は残る。
	for _, failure := range organizeRooms(gracefulCtx, app) {
		messageCtx, cancelMessage := context.WithTimeout(ctx, ownerMessageTimeout)
		app.MessageToOwnerWithError(messageCtx, failure.message, failure.err)
		cancelMessage()
	}
	return okResponse(), nil
}

// roomFailure は、オーナーに直接知らせる失敗。
type roomFailure struct {
	message string
	err     error
}

// organizeRooms は両方のルームの席の処理、案内の投稿、掃除の順に行い、オーナーに直接知らせる失敗をルームごとに1件まで返す。
// YouTube の応答が止まっても席が片づくよう、案内は両方のルームの席を確定した後に投稿する。
// 実行全体の時間切れになったら、残りの処理は行わない。
func organizeRooms(gracefulCtx context.Context, app organizeDatabaseApp) []roomFailure {
	rooms := []struct {
		isMember bool
		label    string
	}{{true, "member room"}, {false, "general room"}}

	var failures []roomFailure
	failed := make(map[bool]bool, len(rooms))
	// runInRooms は両方のルームで run を行い、実行全体の時間切れになったら、残りを行わずに false を返す。
	runInRooms := func(operationName string, run func(ctx context.Context, isMemberRoom bool) error) bool {
		for _, room := range rooms {
			if failed[room.isMember] {
				continue // 同じ原因の失敗を、1回の実行で二重に知らせない。掃除は次の回に行う。
			}
			err := run(gracefulCtx, room.isMember)
			if err == nil {
				continue
			}
			failed[room.isMember] = true

			// Firestore の時間切れは gRPC のエラーで返ることがあり、errors.Is だけでは見分けられない。
			timedOut := gracefulCtx.Err() != nil
			if timedOut || errors.Is(err, context.DeadlineExceeded) {
				slog.ErrorContext(gracefulCtx, "timeout warning in youtube_organize_database during "+operationName, "room", room.label, "error_class", "deadline_exceeded")
			} else {
				slog.ErrorContext(gracefulCtx, "failed to "+operationName, append([]any{"room", room.label}, logging.ErrorClassAttrs("organize_failed", err)...)...)
				failures = append(failures, roomFailure{fmt.Sprintf("failed to %s (%s)", operationName, room.label), err})
			}
			if timedOut {
				return false
			}
		}
		return true
	}

	finished := runInRooms("OrganizeDB", app.OrganizeDB)
	// 席の処理が時間切れでも呼ぶ。確定した席の案内を投稿できなかったことを、ログに残すため。
	app.PostOrganizeReplies(gracefulCtx)
	if finished {
		runInRooms("OrganizeDBDeleteExpiredSeatLimits", app.OrganizeDBDeleteExpiredSeatLimits)
	}
	return failures
}

func main() {
	lambda.Start(OrganizeDatabase)
}
