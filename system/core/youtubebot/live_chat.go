package youtubebot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"unicode/utf8"

	"cloud.google.com/go/firestore"
	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	"google.golang.org/api/youtube/v3"

	"app.modules/core/repository"
	"app.modules/core/utils"
)

const MaxLiveChatMessageLength = 200

func NewYoutubeLiveChatBot(liveChatID string, controller repository.Repository, ctx context.Context) (LiveChatBot, error) {
	var channelYoutubeService *youtube.Service
	var botYoutubeService *youtube.Service

	txErr := controller.FirestoreClient().RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		credentials, err := controller.ReadCredentialsConfig(ctx, tx)
		if err != nil {
			return fmt.Errorf("read YouTube credentials: %w", err)
		}

		// channel
		channelConfig := &oauth2.Config{
			ClientID:     credentials.YoutubeChannelClientID,
			ClientSecret: credentials.YoutubeChannelClientSecret,
			Endpoint: oauth2.Endpoint{
				TokenURL: "https://accounts.google.com/o/oauth2/token",
			},
		}
		channelToken := &oauth2.Token{
			TokenType:    "Bearer",
			RefreshToken: credentials.YoutubeChannelRefreshToken,
		}
		channelTokenSource := channelConfig.TokenSource(ctx, channelToken)
		channelClientOption := option.WithTokenSource(channelTokenSource)
		channelYoutubeService, err = youtube.NewService(ctx, channelClientOption)
		if err != nil {
			return fmt.Errorf("create channel YouTube service: %w", err)
		}

		// bot
		botConfig := &oauth2.Config{
			ClientID:     credentials.YoutubeBotClientID,
			ClientSecret: credentials.YoutubeBotClientSecret,
			Endpoint: oauth2.Endpoint{
				TokenURL: "https://accounts.google.com/o/oauth2/token",
			},
		}
		botToken := &oauth2.Token{
			TokenType:    "Bearer",
			RefreshToken: credentials.YoutubeBotRefreshToken,
		}
		botTokenSource := botConfig.TokenSource(ctx, botToken)
		botClientOption := option.WithTokenSource(botTokenSource)
		botYoutubeService, err = youtube.NewService(ctx, botClientOption)
		if err != nil {
			return fmt.Errorf("create bot YouTube service: %w", err)
		}
		return nil
	})
	if txErr != nil {
		return nil, fmt.Errorf("initialize YouTube services: %w", txErr)
	}

	return &YoutubeLiveChatBot{
		LiveChatID:            liveChatID,
		ChannelYoutubeService: channelYoutubeService,
		BotYoutubeService:     botYoutubeService,
		FirestoreController:   controller,
	}, nil
}

func (b *YoutubeLiveChatBot) ListMessages(ctx context.Context, nextPageToken string) ([]*youtube.LiveChatMessage, string, int, error) {
	// 1回目の試行
	response, err := b.tryListMessages(ctx, nextPageToken, b.currentLiveChatID())
	if err == nil {
		return response.Items, response.NextPageToken, int(response.PollingIntervalMillis), nil
	}

	slog.Error("first call failed in tryListMessages()", "err", err)

	// エラーコードを確認。APIのエラー応答でない（通信エラーやコンテキストのキャンセルなど）場合は、
	// 呼び出し元が errors.Is / errors.As で判別できるよう元のエラーをそのまま返す。
	var errGoogle *googleapi.Error
	if !errors.As(err, &errGoogle) {
		return nil, "", 0, err
	}

	switch errGoogle.Code {
	case 400, 403, 404:
		// live chat idが変わっている可能性があるため、更新して再試行
		if err := b.refreshLiveChatID(ctx); err != nil {
			return nil, "", 0, err
		}
	case 500:
		// 一時的なサーバーエラー。成功扱いにすると空の取得位置が保存され、次回は直近の履歴を
		// 初回取得として再処理してしまうため、呼び出し元にエラーを返して同じ取得位置で再試行させる。
		return nil, "", 0, err
	default:
		slog.Warn("Unknown status code.", "code", errGoogle.Code)
		return nil, "", 0, err
	}

	// 2回目の試行（更新されたLiveChatIDで）
	slog.Info("trying second call in ListMessages()...")
	response, err = b.tryListMessages(ctx, nextPageToken, b.currentLiveChatID())
	if err != nil {
		slog.Error("second call failed in tryListMessages()")
		return nil, "", 0, err
	}

	return response.Items, response.NextPageToken, int(response.PollingIntervalMillis), nil
}

// tryListMessages 指定されたLiveChatIDでメッセージリストを取得する
func (b *YoutubeLiveChatBot) tryListMessages(ctx context.Context, nextPageToken string, liveChatID string) (*youtube.LiveChatMessageListResponse, error) {
	liveChatMessageService := youtube.NewLiveChatMessagesService(b.BotYoutubeService)
	part := []string{
		"snippet",
		"authorDetails",
	}

	listCall := liveChatMessageService.List(liveChatID, part)
	if nextPageToken != "" {
		listCall = listCall.PageToken(nextPageToken)
	}

	response, err := listCall.Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("list live chat messages: %w", err)
	}
	return response, nil
}

func (b *YoutubeLiveChatBot) PostMessage(ctx context.Context, message string) error {
	slog.Info("sending a message to Youtube Live.", "message", message)

	if utf8.RuneCountInString(message) <= MaxLiveChatMessageLength {
		return b.postMessage(ctx, message)
	}
	var messages []string
	for {
		if utf8.RuneCountInString(message) <= MaxLiveChatMessageLength {
			messages = append(messages, message)
			break
		}
		var p int // 文字列中のインデックス
		for i := range message {
			if utf8.RuneCountInString(message[:i]) > MaxLiveChatMessageLength {
				break
			}
			p = i
		}

		// リストに追加
		messages = append(messages, message[:p])
		message = message[p:]
	}
	for _, m := range messages {
		if err := b.postMessage(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

func (b *YoutubeLiveChatBot) postMessage(ctx context.Context, message string) error {
	if len(message) == 0 {
		return errors.New("message length is 0")
	}

	// メッセージ送信を試行
	usedID := b.currentLiveChatID()
	err := b.tryPostMessage(ctx, message, usedID)
	if err == nil {
		return nil
	}

	if isLiveChatEndedError(err) {
		return b.postAfterLiveChatEnded(ctx, message, usedID, err)
	}
	// ctx がキャンセル・期限切れなら再試行しても失敗するだけなので、そのまま返す。
	if ctx.Err() != nil {
		return fmt.Errorf("post live chat message: %w", err)
	}

	// 2回目の試行
	slog.Warn("first post failed; retrying", "err", err)
	usedID = b.currentLiveChatID()
	err = b.tryPostMessage(ctx, message, usedID)
	if err == nil {
		slog.Info("second post succeeded!")
		return nil
	}

	if isLiveChatEndedError(err) {
		return b.postAfterLiveChatEnded(ctx, message, usedID, err)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("post live chat message: %w", err)
	}

	slog.Warn("second post failed; refreshing live chat id", "err", err)

	// live chat idが変わっている可能性があるため、更新して再試行
	if err := b.refreshLiveChatID(ctx); err != nil {
		return err
	}

	// 3回目の試行（更新されたLiveChatIDで）
	usedID = b.currentLiveChatID()
	err = b.tryPostMessage(ctx, message, usedID)
	if err != nil {
		if isLiveChatEndedError(err) {
			return b.postAfterLiveChatEnded(ctx, message, usedID, err)
		}
		slog.Error("third post failed", "err", err)
		return err
	}

	slog.Info("third post succeeded!")
	return nil
}

// currentLiveChatID は、いま使っている live chat id を返す。ID を更新する goroutine と読む goroutine が
// 別になりうる（居座り防止など、同じ配信に投稿する Bot が複数ある）ため、必ずこれを通して読む。
func (b *YoutubeLiveChatBot) currentLiveChatID() string {
	b.liveChatIDMu.RLock()
	defer b.liveChatIDMu.RUnlock()
	return b.LiveChatID
}

func (b *YoutubeLiveChatBot) setLiveChatID(id string) {
	b.liveChatIDMu.Lock()
	defer b.liveChatIDMu.Unlock()
	b.LiveChatID = id
}

// postAfterLiveChatEnded は、usedID への投稿が「チャットは終了している」と断られたときの扱い。
//
// 保存されている live chat id（ほかの Bot が配信の切り替えで更新したもの）が usedID と違うときは、
// こちらの ID が古いだけなので、保存されている ID に入れ替えて1回だけ投稿し直す。
// 同じ、または読めないときは、配信が本当に終わっているので、これまでどおり黙って諦める
// （YouTube の API は呼ばず、通知もしない）。
func (b *YoutubeLiveChatBot) postAfterLiveChatEnded(ctx context.Context, message string, usedID string, endedErr error) error {
	storedID, ok := b.storedLiveChatIDOtherThan(ctx, usedID)
	if !ok {
		handleLiveChatEndedPostFailure(endedErr)
		return nil
	}

	slog.Warn("live chat id was stale; retrying with the stored one", "err", endedErr)
	b.setLiveChatID(storedID)
	err := b.tryPostMessage(ctx, message, storedID)
	if err == nil {
		slog.Info("post succeeded with the stored live chat id")
		return nil
	}
	if handleLiveChatEndedPostFailure(err) {
		return nil
	}
	return fmt.Errorf("post live chat message with the stored live chat id: %w", err)
}

// storedLiveChatIDOtherThan は、保存されている live chat id が usedID と違う（空でない）ときだけ、それを返す。
func (b *YoutubeLiveChatBot) storedLiveChatIDOtherThan(ctx context.Context, usedID string) (string, bool) {
	if b.FirestoreController == nil || ctx.Err() != nil {
		return "", false
	}
	storedID, err := b.FirestoreController.ReadLiveChatID(ctx, nil)
	if err != nil {
		slog.Warn("failed to read the stored live chat id", "err", err)
		return "", false
	}
	if storedID == "" || storedID == usedID {
		return "", false
	}
	return storedID, true
}

func handleLiveChatEndedPostFailure(err error) bool {
	if !isLiveChatEndedError(err) {
		return false
	}

	slog.Warn("post skipped because live chat ended", "err", err)
	return true
}

// tryPostMessage 指定されたLiveChatIDでメッセージを送信する
func (b *YoutubeLiveChatBot) tryPostMessage(ctx context.Context, message string, liveChatID string) error {
	part := []string{"snippet"}
	liveChatMessage := youtube.LiveChatMessage{
		Snippet: &youtube.LiveChatMessageSnippet{
			DisplayMessage: message,
			LiveChatId:     liveChatID,
			TextMessageDetails: &youtube.LiveChatTextMessageDetails{
				MessageText: message,
			},
			Type: "textMessageEvent",
		},
	}
	liveChatMessageService := youtube.NewLiveChatMessagesService(b.BotYoutubeService)
	insertCall := liveChatMessageService.Insert(part, &liveChatMessage)
	_, err := insertCall.Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("insert live chat message: %w", err)
	}
	return nil
}

// refreshLiveChatID live chat idを取得するとともに、firestoreに保存（更新）する
func (b *YoutubeLiveChatBot) refreshLiveChatID(ctx context.Context) error {
	slog.Info(utils.NameOf(b.refreshLiveChatID))

	// 1回目の試行
	response, err := b.fetchActiveBroadcasts(ctx)
	if err != nil {
		slog.Error("first attempt to fetch broadcasts failed", "err", err)
		return err
	}

	if len(response.Items) == 1 {
		return b.updateLiveChatID(ctx, response.Items[0].Snippet.LiveChatId)
	} else if len(response.Items) == 0 {
		slog.Warn("ライブ1個もやってない（1回目）")

		// 配信中にもかかわらずこの結果になる場合がある（未確認）ため、一度だけ再試行する。
		response, err := b.fetchActiveBroadcasts(ctx)
		if err != nil {
			slog.Error("second attempt to fetch broadcasts failed", "err", err)
			return err
		}

		if len(response.Items) == 1 {
			return b.updateLiveChatID(ctx, response.Items[0].Snippet.LiveChatId)
		} else if len(response.Items) == 0 {
			return errors.New("2回試したけどライブ1個もやってない")
		} else {
			return errors.New("more than 2 live broadcasts!: " + strconv.Itoa(len(response.Items)))
		}
	} else {
		return errors.New("more than 2 live broadcasts!: " + strconv.Itoa(len(response.Items)))
	}
}

// fetchActiveBroadcasts アクティブな配信を取得する
func (b *YoutubeLiveChatBot) fetchActiveBroadcasts(ctx context.Context) (*youtube.LiveBroadcastListResponse, error) {
	broadCastsService := youtube.NewLiveBroadcastsService(b.ChannelYoutubeService)
	part := []string{"snippet"}
	listCall := broadCastsService.List(part).BroadcastStatus("active")
	response, err := listCall.Context(ctx).Do()
	if err != nil && ctx.Err() == nil {
		slog.Info("trying second call...")
		// 失敗した場合は再試行
		broadCastsService = youtube.NewLiveBroadcastsService(b.ChannelYoutubeService)
		listCall = broadCastsService.List(part).BroadcastStatus("active")
		response, err = listCall.Context(ctx).Do()
	}
	if err != nil {
		return nil, fmt.Errorf("list active broadcasts: %w", err)
	}
	return response, nil
}

// updateLiveChatID LiveChatIDを更新する
func (b *YoutubeLiveChatBot) updateLiveChatID(ctx context.Context, newLiveChatID string) error {
	slog.Info("new live chat id: " + newLiveChatID)
	if err := b.FirestoreController.UpdateLiveChatID(ctx, nil, newLiveChatID); err != nil {
		return fmt.Errorf("persist live chat ID: %w", err)
	}
	b.setLiveChatID(newLiveChatID)
	return nil
}

// BanUser 指定したユーザー（Youtubeチャンネル）をブロックする。
func (b *YoutubeLiveChatBot) BanUser(ctx context.Context, userID string) error {
	// 1回目の試行
	err := b.tryBanUser(ctx, userID, b.currentLiveChatID())
	if err == nil {
		return nil
	}

	slog.Error("first ban request failed", "err", err)
	// ctx がキャンセル・期限切れなら live chat id の更新・再試行はせず、そのまま返す。
	if ctx.Err() != nil {
		return fmt.Errorf("ban user: %w", err)
	}

	// live chat idが変わっている可能性があるため、更新して再試行
	if err := b.refreshLiveChatID(ctx); err != nil {
		return err
	}

	// 2回目の試行（更新されたLiveChatIDで）
	if err := b.tryBanUser(ctx, userID, b.currentLiveChatID()); err != nil {
		slog.Error("second ban request failed", "err", err)
		return err
	}

	return nil
}

// tryBanUser 指定されたLiveChatIDでユーザーをブロックする
func (b *YoutubeLiveChatBot) tryBanUser(ctx context.Context, userID string, liveChatID string) error {
	part := []string{"snippet"}
	liveChatBan := youtube.LiveChatBan{
		Snippet: &youtube.LiveChatBanSnippet{
			LiveChatId: liveChatID,
			Type:       "permanent",
			BannedUserDetails: &youtube.ChannelProfileDetails{
				ChannelId: userID,
			},
		},
	}
	liveChatBanService := youtube.NewLiveChatBansService(b.BotYoutubeService)
	insertCall := liveChatBanService.Insert(part, &liveChatBan)

	_, err := insertCall.Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("insert live chat ban: %w", err)
	}
	return nil
}
