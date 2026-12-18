package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strconv"
	"time"

	"app.modules/core/workspaceapp"
	"app.modules/internal/logging"

	"app.modules/core/wordsreader"
	"app.modules/core/youtubebot"

	"google.golang.org/api/option"
	"google.golang.org/api/transport"

	"app.modules/core/timeutil"
	"app.modules/core/utils"
)

const (
	MaxRetryIntervalSeconds      = 300
	RetryIntervalCalculationBase = 1.2
)

func Init() (option.ClientOption, context.Context, error) {
	utils.LoadEnv(".env")
	credentialFilePath := os.Getenv("CREDENTIAL_FILE_LOCATION")

	ctx := context.Background()
	//nolint:staticcheck // Credential file path is repo/operator-controlled and restricted to the service account JSON used for this app.
	clientOption := option.WithCredentialsFile(credentialFilePath)

	creds, err := transport.Creds(ctx, clientOption)
	if err != nil {
		return nil, nil, fmt.Errorf("load Google credentials: %w", err)
	}
	fmt.Printf("Project ID: %s\n", creds.ProjectID)
	fmt.Println("Is this the correct project ID? (yes/no)")
	var s string
	if _, err := fmt.Scanln(&s); err != nil {
		return nil, nil, fmt.Errorf("failed to read project confirmation: %w", err)
	}
	if s != "yes" {
		return nil, nil, errors.New("aborted")
	}

	return clientOption, ctx, nil
}

func CheckLongTimeSitting(ctx context.Context, clientOption option.ClientOption) {
	app, err := workspaceapp.NewWorkspaceApp(ctx, false, clientOption)
	if err != nil {
		slog.ErrorContext(ctx, "failed core.NewWorkspaceApp()", logging.ErrorClassAttrs("workspace_init_failed", err)...)
		return
	}

	app.MessageToOwner(ctx, "居座り防止プログラムが起動しました。")

	app.GoroutineCheckLongTimeSitting(ctx)
}

func CalculateRetryIntervalSec(base float64, numContinuousFailed int) float64 {
	return math.Min(MaxRetryIntervalSeconds, math.Pow(base, float64(numContinuousFailed)))
}

func Bot(ctx context.Context, clientOption option.ClientOption) {
	app, err := workspaceapp.NewWorkspaceApp(ctx, true, clientOption)
	if err != nil {
		slog.ErrorContext(ctx, "failed core.NewWorkspaceApp()", logging.ErrorClassAttrs("workspace_init_failed", err)...)
		return
	}
	defer app.CloseFirestoreClient()

	app.ConfigureMyPageEntryURL(ctx, os.Getenv(utils.MyPageEntryURLEnv))

	utils.LogSeatAppearanceWriterCapability(ctx)

	ngWordConfig, err := loadNGWordConfig(ctx, clientOption, app.Configs.Constants.BotConfigSpreadsheetID)
	if err != nil {
		app.MessageToOwnerWithError(ctx, "failed loadNGWordConfig()", err)
		return
	}

	app.MessageToOwner(ctx, fmt.Sprintf("Botが起動しました。\n全規制ワード数: %d", ngWordConfig.Count()))
	defer func() { // when error occurred
		app.MessageToLiveChat(ctx, "エラーが起きたため終了します。お手数ですが管理者に連絡してください。")
		app.MessageToOwner(ctx, "app stopped!!")
	}()

	go CheckLongTimeSitting(ctx, clientOption) // 居座り防止処理を並行実行
	// 希望席数の照合を並行実行（読み取りとログだけ）
	go app.GoroutineCheckDesiredSeatsParity(ctx, os.Getenv(workspaceapp.SeatParityRoomConfigEnv))

	// 案内が必要な発言かを判定して件数だけを数える試験機能。既定ではオフで、環境変数が count のときだけ動く。
	stopChatHintJudge := app.StartChatHintJudge(ctx, os.Getenv)
	defer stopChatHintJudge()

	checkDesiredMaxSeatsIntervalSec := app.Configs.Constants.CheckDesiredMaxSeatsIntervalSec

	lastCheckedDesiredMaxSeats := timeutil.JstNow()

	const MinimumTryTimesToNotify = 2
	numContinuousRetrieveNextPageTokenFailed := 0
	numContinuousListMessagesFailed := 0

	for {
		// max_seatsを変えるか確認
		if timeutil.JstNow().After(lastCheckedDesiredMaxSeats.Add(time.Duration(checkDesiredMaxSeatsIntervalSec) * time.Second)) {
			slog.Info("checking desired max seats")
			constants, err := app.Repository.ReadSystemConstantsConfig(ctx, nil)
			if err != nil {
				app.MessageToOwnerWithError(ctx, "app.firestoreController.ReadSystemConstantsConfig(ctx)でエラー", err)
			} else {
				if constants.DesiredMaxSeats != constants.MaxSeats || constants.DesiredMemberMaxSeats != constants.MemberMaxSeats {
					if err := app.AdjustMaxSeats(ctx); err != nil {
						app.MessageToOwnerWithError(ctx, "failed app.AdjustMaxSeats()", err)
					}
				}
			}
			lastCheckedDesiredMaxSeats = timeutil.JstNow()
		}

		// page token取得
		pageToken, err := app.GetNextPageToken(ctx, nil)
		if err != nil {
			numContinuousRetrieveNextPageTokenFailed += 1
			if numContinuousRetrieveNextPageTokenFailed >= MinimumTryTimesToNotify {
				app.MessageToOwnerWithError(ctx, "（"+strconv.Itoa(numContinuousRetrieveNextPageTokenFailed)+"回目） failed to retrieve next page token", err)
			}
			waitSeconds := CalculateRetryIntervalSec(RetryIntervalCalculationBase, numContinuousRetrieveNextPageTokenFailed)
			time.Sleep(time.Duration(waitSeconds) * time.Second)
			continue
		} else {
			numContinuousRetrieveNextPageTokenFailed = 0
		}

		// fetch and process chat messages
		lastChatFetched, pollingIntervalMillis, err := pollLiveChatPage(ctx, app, ngWordConfig, pageToken)
		if err != nil {
			numContinuousListMessagesFailed += 1
			if numContinuousListMessagesFailed >= MinimumTryTimesToNotify {
				app.MessageToOwnerWithError(ctx, "（"+strconv.Itoa(numContinuousListMessagesFailed)+
					"回目） failed to retrieve chat messages", err)
			}
			waitSeconds := CalculateRetryIntervalSec(RetryIntervalCalculationBase, numContinuousListMessagesFailed)
			time.Sleep(time.Duration(waitSeconds) * time.Second)
			continue
		} else {
			numContinuousListMessagesFailed = 0
		}

		// 前回の取得時刻から、YouTube指定のポーリング間隔と設定上の最小間隔のうち長い方だけ待つ
		pollingInterval := time.Duration(pollingIntervalMillis) * time.Millisecond
		minimumInterval := time.Duration(app.Configs.Constants.SleepIntervalMilli) * time.Millisecond
		sleepInterval := timeutil.NoNegativeDuration(max(pollingInterval, minimumInterval) - timeutil.JstNow().Sub(lastChatFetched))
		slog.Info(fmt.Sprintf("waiting for %.2f seconds...\n\n", sleepInterval.Seconds()))
		time.Sleep(sleepInterval)
	}
}

// pollLiveChatPage は pageToken の位置からチャットを1ページ取得し、取得位置を保存してからメッセージを処理する。
// 取得に失敗したときは取得位置を保存せず、メッセージも処理しない。呼び出し元は保存済みの同じ取得位置から再試行する。
func pollLiveChatPage(ctx context.Context, app *workspaceapp.WorkspaceApp, ngWordConfig workspaceapp.NGWordConfig, pageToken string) (time.Time, int, error) {
	chatMessages, nextPageToken, pollingIntervalMillis, err := app.ListLiveChatMessages(ctx, pageToken)
	if err != nil {
		return time.Time{}, 0, fmt.Errorf("fetch live chat page: %w", err)
	}
	lastChatFetched := timeutil.JstNow()

	// save nextPageToken
	if err := app.SaveNextPageToken(ctx, nextPageToken); err != nil {
		app.MessageToOwnerWithError(ctx, "(1回目) failed to save next page token", err)
		// 少し待ってから再試行
		time.Sleep(3 * time.Second)
		err2 := app.SaveNextPageToken(ctx, nextPageToken)
		if err2 != nil {
			app.MessageToOwnerWithError(ctx, "(2回目) failed to save next page token", err2)
			// pass
		}
	}

	// process the command (includes not command)
	for _, chatMessage := range chatMessages {
		if youtubebot.IsFanFundingEvent(chatMessage) {
			eventJSON, err := json.MarshalIndent(chatMessage, "", "  ")
			if err != nil {
				slog.WarnContext(ctx, "failed to marshal fan funding event", "error", err)
				eventJSON = []byte(chatMessage.Id)
			}
			app.MessageToOwner(ctx, fmt.Sprintf("Fan funding event:\n```%s```", eventJSON))
		}

		// only if chatMessage has text message content
		if !youtubebot.HasTextMessageByAuthor(chatMessage) {
			continue
		}

		message := youtubebot.ExtractTextMessageByAuthor(chatMessage)
		channelID := youtubebot.ExtractAuthorChannelID(chatMessage)
		displayName := youtubebot.ExtractAuthorDisplayName(chatMessage)
		profileImageURL := youtubebot.ExtractAuthorProfileImageURL(chatMessage)
		isModerator := youtubebot.IsChatMessageByModerator(chatMessage)
		isOwner := youtubebot.IsChatMessageByOwner(chatMessage)
		isMember := isOwner || youtubebot.IsChatMessageByMember(chatMessage)
		if err := app.ProcessMessage(ctx, ngWordConfig, message, channelID, displayName, profileImageURL, isModerator, isOwner, isMember); err != nil {
			app.MessageToOwnerWithError(ctx, "error in ProcessMessage()", err)
		}
	}
	return lastChatFetched, pollingIntervalMillis, nil
}

func loadNGWordConfig(
	ctx context.Context,
	clientOption option.ClientOption,
	spreadsheetID string,
) (workspaceapp.NGWordConfig, error) {
	slog.InfoContext(ctx, "initializing spreadsheet reader...")

	wordsReader, err := wordsreader.NewSpreadsheetReader(ctx, clientOption, spreadsheetID, "01", "02")
	if err != nil {
		return workspaceapp.NGWordConfig{}, fmt.Errorf("in NewSpreadsheetReader(): %w", err)
	}

	slog.InfoContext(ctx, "reading block regexes...")

	blockRegexesForChatMessage, blockRegexesForChannelName, err := wordsReader.ReadBlockRegexes(ctx)
	if err != nil {
		return workspaceapp.NGWordConfig{}, fmt.Errorf("in ReadBlockRegexes(): %w", err)
	}

	slog.InfoContext(ctx, "reading notification regexes...")

	notificationRegexesForChatMessage, notificationRegexesForChannelName, err := wordsReader.ReadNotificationRegexes(ctx)
	if err != nil {
		return workspaceapp.NGWordConfig{}, fmt.Errorf("in ReadNotificationRegexes(): %w", err)
	}

	return workspaceapp.NewNGWordConfig(
		blockRegexesForChatMessage,
		blockRegexesForChannelName,
		notificationRegexesForChatMessage,
		notificationRegexesForChannelName,
	), nil
}

func main() {
	clientOption, ctx, err := Init()
	if err != nil {
		panic(err)
	}

	Bot(ctx, clientOption)
}
