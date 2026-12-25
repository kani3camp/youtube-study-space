package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"

	"app.modules/core/repository"
	"app.modules/core/seatcapacity"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp"
	"app.modules/internal/awsruntime"
	"app.modules/internal/logging"
)

func init() {
	logging.InitLogger()
}

type SetMaxSeatsParams struct {
	DesiredMaxSeats       int `json:"desired_max_seats"`
	DesiredMemberMaxSeats int `json:"desired_member_max_seats"`
}

type SetMaxSeatsResponse struct {
	Result  string `json:"result"`
	Message string `json:"message"`
}

func SetDesiredMaxSeats(ctx context.Context, request events.APIGatewayProxyRequest) (events.APIGatewayProxyResponse, error) {
	slog.Info(utils.NameOf(SetDesiredMaxSeats))

	// Lambdaタイムアウトの5秒前にキャンセルされる派生コンテキストを作成
	gracefulCtx, cancel := awsruntime.CreateGracefulContext(ctx, awsruntime.DefaultGraceSeconds)
	defer cancel()

	var params SetMaxSeatsParams
	if err := json.Unmarshal([]byte(request.Body), &params); err != nil {
		return events.APIGatewayProxyResponse{}, fmt.Errorf("unmarshal request body: %w", err)
	}

	if params.DesiredMaxSeats > seatcapacity.MaxSeats || params.DesiredMemberMaxSeats > seatcapacity.MaxSeats {
		slog.WarnContext(ctx, "desired seats exceed the limit",
			"desired_general", params.DesiredMaxSeats, "desired_member", params.DesiredMemberMaxSeats, "limit", seatcapacity.MaxSeats)
		return errorResponse(http.StatusBadRequest, "desired seats exceed the limit"), nil
	}

	clientOption, err := awsruntime.FirestoreClientOption()
	if err != nil {
		return events.APIGatewayProxyResponse{}, fmt.Errorf("load Firestore client option: %w", err)
	}

	app, err := workspaceapp.NewWorkspaceAppWithoutMenu(gracefulCtx, clientOption)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return events.APIGatewayProxyResponse{}, fmt.Errorf("timeout during NewWorkspaceApp: %w", err)
		}
		return events.APIGatewayProxyResponse{}, fmt.Errorf("initialize workspace app: %w", err)
	}
	defer app.CloseFirestoreClient()

	if app.Configs.Constants.YoutubeMembershipEnabled {
		if params.DesiredMaxSeats <= 0 || params.DesiredMemberMaxSeats <= 0 {
			body, _ := json.Marshal(SetMaxSeatsResponse{Result: "error", Message: "invalid parameter"}) //nolint:errcheck // This fixed string-only response cannot contain an unsupported JSON value.
			return events.APIGatewayProxyResponse{
				StatusCode: http.StatusBadRequest,
				Headers:    map[string]string{"Access-Control-Allow-Origin": "*"},
				Body:       string(body),
			}, nil
		}
	} else {
		if params.DesiredMaxSeats <= 0 || params.DesiredMemberMaxSeats != 0 {
			body, _ := json.Marshal(SetMaxSeatsResponse{Result: "error", Message: "invalid parameter"}) //nolint:errcheck // This fixed string-only response cannot contain an unsupported JSON value.
			return events.APIGatewayProxyResponse{
				StatusCode: http.StatusBadRequest,
				Headers:    map[string]string{"Access-Control-Allow-Origin": "*"},
				Body:       string(body),
			}, nil
		}
	}

	// transaction not necessary
	if err := syncDesiredSeats(gracefulCtx, app.Repository, params); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			slog.ErrorContext(ctx, "timeout warning in set_desired_max_seats during syncDesiredSeats", "err", err)
			return errorResponse(http.StatusGatewayTimeout, "timeout during UpdateDesiredSeats"), nil
		}
		slog.ErrorContext(ctx, "failed to sync desired seats", "err", err)
		app.MessageToOwnerWithError(ctx, "failed UpdateDesiredSeats", err)
		return errorResponse(http.StatusInternalServerError, "failed UpdateDesiredSeats"), nil
	}

	body, _ := json.Marshal(SetMaxSeatsResponse{ //nolint:errcheck // This string-only response cannot contain an unsupported JSON value.
		Result:  awsruntime.OK,
		Message: "",
	})

	return events.APIGatewayProxyResponse{
		StatusCode: http.StatusOK,
		Headers: map[string]string{
			"Access-Control-Allow-Origin": "*",
		},
		Body:            string(body),
		IsBase64Encoded: false,
	}, nil
}

// syncDesiredSeats は希望席数を config/constants に反映する。
//
// YouTubeモニターは希望値と現在値が異なる間、座席の変化のたびに呼び出すため、同じ値の書き込みを繰り返さない。
// 比較には呼び出しごとに読み直した最新の値を使う。NewWorkspaceAppWithoutMenu が読んだ設定は初期化処理（外部サービスの接続など）の
// 前の値であり、他のLambdaやAdjustMaxSeatsによる更新を取りこぼし得るため使わない。
// 一般席・メンバー席の両方が一致するときだけ書き込みを省き、どちらかが異なるときは2項目を1回の更新で書く。
func syncDesiredSeats(ctx context.Context, repo repository.Repository, params SetMaxSeatsParams) error {
	current, err := repo.ReadSystemConstantsConfig(ctx, nil)
	if err != nil {
		return fmt.Errorf("read system constants config: %w", err)
	}
	if current.DesiredMaxSeats == params.DesiredMaxSeats && current.DesiredMemberMaxSeats == params.DesiredMemberMaxSeats {
		return nil
	}
	if err := repo.UpdateDesiredSeats(ctx, nil, params.DesiredMaxSeats, params.DesiredMemberMaxSeats); err != nil {
		return fmt.Errorf("update desired seats: %w", err)
	}
	return nil
}

func errorResponse(statusCode int, message string) events.APIGatewayProxyResponse {
	body, _ := json.Marshal(SetMaxSeatsResponse{Result: "error", Message: message}) //nolint:errcheck // This string-only response cannot contain an unsupported JSON value.
	return events.APIGatewayProxyResponse{
		StatusCode: statusCode,
		Headers:    map[string]string{"Access-Control-Allow-Origin": "*"},
		Body:       string(body),
	}
}

func main() {
	lambda.Start(SetDesiredMaxSeats)
}
