package youtubebot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"cloud.google.com/go/firestore"
	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	"google.golang.org/api/youtube/v3"

	"app.modules/core/repository"
	"app.modules/core/utils"
	"app.modules/internal/logging"
)

const MaxLiveChatMessageLength = 200

type postSkipRecorderKey struct{}

// PostSkipRecorder は、PostMessage が配信の終了のために投稿せずに nil を返したかを呼び出し元へ伝える。
// PostMessage の戻り値（この場合は nil）を変えずに、「投稿できた」と「投稿しなかった」を区別するために使う。
type PostSkipRecorder struct {
	skipped atomic.Bool
}

// WithPostSkipRecorder は、この ctx で呼ぶ PostMessage の投稿の見送りを記録する recorder を返す。
func WithPostSkipRecorder(ctx context.Context) (context.Context, *PostSkipRecorder) {
	recorder := &PostSkipRecorder{}
	return context.WithValue(ctx, postSkipRecorderKey{}, recorder), recorder
}

// RecordPostSkipped は、投稿を見送ったことを ctx の recorder へ記録する。recorder がなければ何もしない。
// LiveChatBot の実装が、投稿せずに nil を返すときに呼ぶ。
func RecordPostSkipped(ctx context.Context) {
	if recorder, ok := ctx.Value(postSkipRecorderKey{}).(*PostSkipRecorder); ok {
		recorder.skipped.Store(true)
	}
}

// Skipped は、投稿を1つでも見送ったかを返す。
func (r *PostSkipRecorder) Skipped() bool { return r.skipped.Load() }

// defaultReadTimeout は、チャットの取得と配信の一覧取得 1 回あたりの期限。
// どちらも通常は数秒以内に返るため、応答が止まったときに取得のループが黙って止まり続けない長さにする。
// 期限切れは通信エラーと同じく呼び出し元へ返り、同じ取得位置からの再試行と失敗の通知に乗る。
//
// NOTE: 返信の送信（PostMessage）には付けていない。期限切れでも送信済みのことがあり、再試行で二重に投稿し得るため。
const defaultReadTimeout = 30 * time.Second

// initReadTimeout は、初期化で認証情報を読むときの期限。
// 止まった読み取りが、Bot の停止の期限まで停止を遅らせたり、次の試行へ進めなくしたりしないようにする。
const initReadTimeout = 10 * time.Second

const googleTokenURL = "https://accounts.google.com/o/oauth2/token"

// newOAuthConfig は、トークン更新の設定を返す。
// 認証情報の送り方（AuthStyle）を明示するのは、自動判定だと、1 回目が失敗したときに方式を変えて同じ更新を再試行し、
// 1 回の更新で通信が 2 回（期限の 2 倍）かかり得るため。Google のトークンの endpoint は、認証情報をリクエスト本文で受け付ける。
func newOAuthConfig(clientID, clientSecret, tokenURL string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Endpoint: oauth2.Endpoint{
			TokenURL:  tokenURL,
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}
}

// tokenSourceContext は、認証トークンの更新通信にも期限を付ける context を返す。
// oauth2 のトークン更新は、API 呼び出しの context ではなく TokenSource を作った context の HTTP クライアントを使うため、
// ここで期限つきのクライアントを渡さないと、トークン更新の応答が止まったときに API 呼び出しの期限が効かない。
func tokenSourceContext(ctx context.Context, timeout time.Duration) context.Context {
	return context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Timeout: timeout})
}

// withReadTimeout は、取得系の呼び出し 1 回分の期限つき context を返す。
func (b *YoutubeLiveChatBot) withReadTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := b.readTimeout
	if timeout <= 0 {
		timeout = defaultReadTimeout
	}
	return context.WithTimeout(ctx, timeout)
}

func NewYoutubeLiveChatBot(liveChatID string, controller repository.Repository, ctx context.Context) (LiveChatBot, error) {
	var channelYoutubeService *youtube.Service
	var botYoutubeService *youtube.Service

	// NOTE: ctx はこの関数が返った後もトークンの更新に使われ続けるため、期限は読み取りだけに付ける。
	readCtx, cancel := context.WithTimeout(ctx, initReadTimeout)
	defer cancel()
	txErr := controller.FirestoreClient().RunTransaction(readCtx, func(txCtx context.Context, tx *firestore.Transaction) error {
		credentials, err := controller.ReadCredentialsConfig(txCtx, tx)
		if err != nil {
			return fmt.Errorf("read YouTube credentials: %w", err)
		}

		// channel
		channelConfig := newOAuthConfig(credentials.YoutubeChannelClientID, credentials.YoutubeChannelClientSecret, googleTokenURL)
		channelToken := &oauth2.Token{
			TokenType:    "Bearer",
			RefreshToken: credentials.YoutubeChannelRefreshToken,
		}
		channelTokenSource := channelConfig.TokenSource(tokenSourceContext(ctx, defaultReadTimeout), channelToken)
		channelClientOption := option.WithTokenSource(channelTokenSource)
		channelYoutubeService, err = youtube.NewService(ctx, channelClientOption)
		if err != nil {
			return fmt.Errorf("create channel YouTube service: %w", err)
		}

		// bot
		botConfig := newOAuthConfig(credentials.YoutubeBotClientID, credentials.YoutubeBotClientSecret, googleTokenURL)
		botToken := &oauth2.Token{
			TokenType:    "Bearer",
			RefreshToken: credentials.YoutubeBotRefreshToken,
		}
		botTokenSource := botConfig.TokenSource(tokenSourceContext(ctx, defaultReadTimeout), botToken)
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
	response, err := b.tryListMessages(ctx, nextPageToken, b.LiveChatID)
	if err == nil {
		return response.Items, response.NextPageToken, int(response.PollingIntervalMillis), nil
	}

	slog.Error("first call failed in tryListMessages()", logging.ErrorClassAttrs("list_failed", err)...)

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
	response, err = b.tryListMessages(ctx, nextPageToken, b.LiveChatID)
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

	ctx, cancel := b.withReadTimeout(ctx)
	defer cancel()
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
	err := b.tryPostMessage(ctx, message, b.LiveChatID)
	if err == nil {
		return nil
	}

	if handleLiveChatEndedPostFailure(ctx, err) {
		return nil
	}
	// ctx がキャンセル・期限切れなら再試行しても失敗するだけなので、そのまま返す。
	if ctx.Err() != nil {
		return fmt.Errorf("post live chat message: %w", err)
	}

	// 2回目の試行
	slog.Warn("first post failed; retrying", logging.ErrorClassAttrs("post_failed", err)...)
	err = b.tryPostMessage(ctx, message, b.LiveChatID)
	if err == nil {
		slog.Info("second post succeeded!")
		return nil
	}

	if handleLiveChatEndedPostFailure(ctx, err) {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("post live chat message: %w", err)
	}

	slog.Warn("second post failed; refreshing live chat id", logging.ErrorClassAttrs("post_failed", err)...)

	// live chat idが変わっている可能性があるため、更新して再試行
	if err := b.refreshLiveChatID(ctx); err != nil {
		return err
	}

	// 3回目の試行（更新されたLiveChatIDで）
	err = b.tryPostMessage(ctx, message, b.LiveChatID)
	if err != nil {
		if handleLiveChatEndedPostFailure(ctx, err) {
			return nil
		}
		// 最終的な失敗の ERROR ログや知らせは、呼び出し元（MessageToLiveChat）が1件だけ出す。
		slog.Warn("third post failed", logging.ErrorClassAttrs("post_failed", err)...)
		return err
	}

	slog.Info("third post succeeded!")
	return nil
}

func handleLiveChatEndedPostFailure(ctx context.Context, err error) bool {
	if !isLiveChatEndedError(err) {
		return false
	}

	RecordPostSkipped(ctx)
	slog.Warn("post skipped because live chat ended", logging.ErrorClassAttrs("live_chat_ended", err)...)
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
		slog.Warn("first attempt to fetch broadcasts failed", logging.ErrorClassAttrs("fetch_broadcasts_failed", err)...)
		return err
	}

	if len(response.Items) == 1 {
		return b.updateLiveChatID(ctx, response.Items[0].Snippet.LiveChatId)
	} else if len(response.Items) == 0 {
		slog.Warn("ライブ1個もやってない（1回目）")

		// 配信中にもかかわらずこの結果になる場合がある（未確認）ため、一度だけ再試行する。
		response, err := b.fetchActiveBroadcasts(ctx)
		if err != nil {
			slog.Warn("second attempt to fetch broadcasts failed", logging.ErrorClassAttrs("fetch_broadcasts_failed", err)...)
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
	response, err := b.listActiveBroadcastsOnce(ctx, broadCastsService, part)
	if err != nil && ctx.Err() == nil {
		slog.Info("trying second call...")
		// 失敗した場合は再試行
		broadCastsService = youtube.NewLiveBroadcastsService(b.ChannelYoutubeService)
		response, err = b.listActiveBroadcastsOnce(ctx, broadCastsService, part)
	}
	if err != nil {
		return nil, fmt.Errorf("list active broadcasts: %w", err)
	}
	return response, nil
}

// listActiveBroadcastsOnce は、アクティブな配信の一覧を 1 回だけ、期限つきで取得する。
func (b *YoutubeLiveChatBot) listActiveBroadcastsOnce(ctx context.Context, service *youtube.LiveBroadcastsService, part []string) (*youtube.LiveBroadcastListResponse, error) {
	ctx, cancel := b.withReadTimeout(ctx)
	defer cancel()
	response, err := service.List(part).BroadcastStatus("active").Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("list active broadcasts once: %w", err)
	}
	return response, nil
}

// updateLiveChatID LiveChatIDを更新する
func (b *YoutubeLiveChatBot) updateLiveChatID(ctx context.Context, newLiveChatID string) error {
	slog.Info("new live chat id: " + newLiveChatID)
	if err := b.FirestoreController.UpdateLiveChatID(ctx, nil, newLiveChatID); err != nil {
		return fmt.Errorf("persist live chat ID: %w", err)
	}
	b.LiveChatID = newLiveChatID
	return nil
}

// BanUser 指定したユーザー（Youtubeチャンネル）をブロックする。
func (b *YoutubeLiveChatBot) BanUser(ctx context.Context, userID string) error {
	// 1回目の試行
	err := b.tryBanUser(ctx, userID, b.LiveChatID)
	if err == nil {
		return nil
	}

	slog.Error("first ban request failed", logging.ErrorClassAttrs("ban_failed", err)...)
	// ctx がキャンセル・期限切れなら live chat id の更新・再試行はせず、そのまま返す。
	if ctx.Err() != nil {
		return fmt.Errorf("ban user: %w", err)
	}

	// live chat idが変わっている可能性があるため、更新して再試行
	if err := b.refreshLiveChatID(ctx); err != nil {
		return err
	}

	// 2回目の試行（更新されたLiveChatIDで）
	if err := b.tryBanUser(ctx, userID, b.LiveChatID); err != nil {
		slog.Error("second ban request failed", logging.ErrorClassAttrs("ban_failed", err)...)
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
