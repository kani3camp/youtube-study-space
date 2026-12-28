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

type replyTextLogKey struct{}

// WithReplyTextLog は、この ctx で呼ぶ PostMessage と PostMessageOnce に、返信の全文を INFO ログへ出させる。
//
// NOTE: 返信の文には視聴者の表示名や作業名が入る。CloudWatch Logs のように残り続ける所へ流れないよう、
// 付けなければ全文は出ない。ログが配信用 PC の端末にだけ出る Bot が使う。
func WithReplyTextLog(ctx context.Context) context.Context {
	return context.WithValue(ctx, replyTextLogKey{}, true)
}

// logReplyText は、ctx が WithReplyTextLog を通っているときだけ、返信の全文をログへ出す。
func logReplyText(ctx context.Context, message string) {
	if enabled, ok := ctx.Value(replyTextLogKey{}).(bool); ok && enabled {
		slog.InfoContext(ctx, "sending a message to Youtube Live.", "message", message)
	}
}

// defaultReadTimeout は、チャットの取得と配信の一覧取得 1 回あたりの期限。
// どちらも通常は数秒以内に返るため、応答が止まったときに取得のループが黙って止まり続けない長さにする。
// 期限切れは通信エラーと同じく呼び出し元へ返り、同じ取得位置からの再試行と失敗の通知に乗る。
const defaultReadTimeout = 30 * time.Second

// writeTimeout は、返信の投稿と利用者のブロックの、通信 1 回あたりの期限。
// Bot は発言を 1 件ずつ処理するため、期限がないと、応答の来ない 1 件が全員の発言の処理を止め続ける
// （接続が生きていれば、HTTP/2 の生存確認でも切れない）。
// 取得の期限より短い 10 秒にするのは、1 ページの返信が 5 件続けて期限まで待っても、Bot の停止の期限
// （cmd/youtube-bot の drainTimeout、60 秒）に収まるようにするため。
//
// NOTE: 期限切れでも、YouTube には届いていることがある。返信は二重に投稿し得るので、期限切れの後は再送しない
// （stopsRetryingWrite を参照）。その返信が届かないことより、Bot が止まり続けないことを優先する。
// 認証トークンの更新は呼び出しの ctx では止まらないので、更新の応答が止まったときだけは、更新の期限
// （defaultReadTimeout）まで待つ。
const writeTimeout = 10 * time.Second

// rateLimitRetryWait は、投稿が速すぎると断られた返信を、1回だけ送り直すまでの待ち時間。
// 待つ間はほかの発言の処理も止まるので、短くする。
const rateLimitRetryWait = time.Second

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

// NewYoutubeLiveChatBot は、読み取り済みの credentials で YouTube につなぐ Bot を作る。通信はしない。
//
// NOTE: ctx はこの関数が返った後もトークンの更新に使われ続けるため、期限つきのものを渡さない。
func NewYoutubeLiveChatBot(credentials repository.CredentialsConfigDoc, controller repository.Repository, ctx context.Context) (LiveChatBot, error) {
	// channel
	channelConfig := newOAuthConfig(credentials.YoutubeChannelClientID, credentials.YoutubeChannelClientSecret, googleTokenURL)
	channelToken := &oauth2.Token{
		TokenType:    "Bearer",
		RefreshToken: credentials.YoutubeChannelRefreshToken,
	}
	channelTokenSource := channelConfig.TokenSource(tokenSourceContext(ctx, defaultReadTimeout), channelToken)
	channelYoutubeService, err := youtube.NewService(ctx, option.WithTokenSource(channelTokenSource))
	if err != nil {
		return nil, fmt.Errorf("create channel YouTube service: %w", err)
	}

	// bot
	botConfig := newOAuthConfig(credentials.YoutubeBotClientID, credentials.YoutubeBotClientSecret, googleTokenURL)
	botToken := &oauth2.Token{
		TokenType:    "Bearer",
		RefreshToken: credentials.YoutubeBotRefreshToken,
	}
	botTokenSource := botConfig.TokenSource(tokenSourceContext(ctx, defaultReadTimeout), botToken)
	botYoutubeService, err := youtube.NewService(ctx, option.WithTokenSource(botTokenSource))
	if err != nil {
		return nil, fmt.Errorf("create bot YouTube service: %w", err)
	}

	return &YoutubeLiveChatBot{
		LiveChatID:            credentials.YoutubeLiveChatID,
		ChannelYoutubeService: channelYoutubeService,
		BotYoutubeService:     botYoutubeService,
		FirestoreController:   controller,
	}, nil
}

// ListMessages は position から1ページ取得する。
// 配信が切り替わっていたら、新しいチャットを取得位置なしで取得する。
//
// NOTE: 取得位置なしで取得すると直近の履歴が返る。処理済みのコマンドや、Bot が見ていない間の古いコマンドが含まれ得るため、
// そのページの発言は返さず、次の取得位置を得ることだけに使う（まとめて実行すると、多くの人の席や注文が一斉に変わる）。
func (b *YoutubeLiveChatBot) ListMessages(ctx context.Context, position repository.LiveChatPosition) (LiveChatPage, error) {
	// 返信側（別プロセスを含む）が先に配信の切り替わりに気づいていたら、ここで追いつく。
	b.setLiveChatID(position.LiveChatID)

	// 1回目の試行
	page, err := b.listPage(ctx, position)
	if err == nil {
		return page, nil
	}

	slog.Error("first call failed in tryListMessages()", logging.ErrorClassAttrs("list_failed", err)...)

	// エラーコードを確認。APIのエラー応答でない（通信エラーやコンテキストのキャンセルなど）場合は、
	// 呼び出し元が errors.Is / errors.As で判別できるよう元のエラーをそのまま返す。
	var errGoogle *googleapi.Error
	if !errors.As(err, &errGoogle) {
		return LiveChatPage{}, err
	}

	switch errGoogle.Code {
	case 400, 403, 404:
		// live chat idが変わっている可能性があるため、更新して再試行
		if err := b.refreshLiveChatID(ctx); err != nil {
			return LiveChatPage{}, err
		}
	case 500:
		// 一時的なサーバーエラー。成功扱いにすると空の取得位置が保存され、その間の発言を処理できなくなるため、
		// 呼び出し元にエラーを返して同じ取得位置で再試行させる。
		return LiveChatPage{}, err
	default:
		slog.Warn("Unknown status code.", "code", errGoogle.Code)
		return LiveChatPage{}, err
	}

	if currentID := b.currentLiveChatID(); currentID != position.LiveChatID {
		slog.Info("live chat switched; discarding the page token of the previous chat")
		position = repository.LiveChatPosition{LiveChatID: currentID, PageToken: ""}
	}

	// 2回目の試行（更新されたLiveChatIDで）
	slog.Info("trying second call in ListMessages()...")
	page, err = b.listPage(ctx, position)
	if position.PageToken != "" && isPageTokenInvalidError(err) {
		// チャット ID は配信中のものと一致しているので、取得位置のほうが使えない。別のチャットの取得位置が
		// 保存されていたときなどに起きる。再試行しても直らないため、取得位置なしで取り直す。
		slog.Warn("page token rejected by the active live chat; discarding it")
		page, err = b.listPage(ctx, repository.LiveChatPosition{LiveChatID: position.LiveChatID, PageToken: ""})
	}
	if err != nil {
		slog.Error("second call failed in tryListMessages()")
		return LiveChatPage{}, err
	}
	return page, nil
}

// listPage は position から1ページ取得する。取得位置なしで取得した発言は、返さずに数だけを数える。
func (b *YoutubeLiveChatBot) listPage(ctx context.Context, position repository.LiveChatPosition) (LiveChatPage, error) {
	response, err := b.tryListMessages(ctx, position.PageToken, position.LiveChatID)
	if err != nil {
		return LiveChatPage{}, err
	}
	page := LiveChatPage{
		Messages:              response.Items,
		Next:                  repository.LiveChatPosition{LiveChatID: position.LiveChatID, PageToken: response.NextPageToken},
		PollingIntervalMillis: int(response.PollingIntervalMillis),
	}
	if position.PageToken == "" {
		page.SkippedMessages = len(page.Messages)
		page.Messages = nil
	}
	return page, nil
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
	logReplyText(ctx, message)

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

// PostMessageOnce は指定された配信に1投稿だけ試す。YouTube が投稿を受け付けたか判断できない失敗でも再送しない。
func (b *YoutubeLiveChatBot) PostMessageOnce(ctx context.Context, liveChatID, message string) error {
	if message == "" || utf8.RuneCountInString(message) > MaxLiveChatMessageLength {
		return errors.New("invalid single live chat message length")
	}
	logReplyText(ctx, message)
	err := b.tryPostMessage(ctx, message, liveChatID)
	if handleLiveChatEndedPostFailure(ctx, err) {
		return nil
	}
	return err
}

// postResult は、postMessage の1回の試行の結果。
type postResult int

const (
	postSucceeded postResult = iota
	postFailed               // 失敗した。次の試行へ進む
	postGaveUp               // 配信が終わっているので、黙って諦める
)

func (b *YoutubeLiveChatBot) postMessage(ctx context.Context, message string) error {
	if len(message) == 0 {
		return errors.New("message length is 0")
	}

	// 保存された live chat id への追従は、1回の投稿につき1回まで。試行の回数は、追従の1回を含めても最大4回になる。
	followed := false
	post := func() (postResult, error) {
		usedID := b.currentLiveChatID()
		err := b.tryPostMessage(ctx, message, usedID)
		if err == nil {
			return postSucceeded, nil
		}
		if !isLiveChatEndedError(err) {
			return postFailed, err
		}
		// 終了と断られたのは、別の Bot が先に切り替わりに気づいて、保存された ID が新しくなっているからかもしれない。
		// どの試行で断られても、同じように追従する。
		if !followed {
			if savedID, ok := b.savedLiveChatIDOtherThan(ctx, usedID); ok {
				followed = true
				b.setLiveChatID(savedID)
				err = b.tryPostMessage(ctx, message, savedID)
				if err == nil {
					return postSucceeded, nil
				}
				if !isLiveChatEndedError(err) {
					return postFailed, err
				}
			}
		}
		handleLiveChatEndedPostFailure(ctx, err)
		return postGaveUp, nil
	}

	// メッセージ送信を試行
	result, err := post()
	if result != postFailed {
		return nil
	}
	if stopsRetryingWrite(ctx, err) {
		return fmt.Errorf("post live chat message: %w", err)
	}

	// 投稿が速すぎると断られたときは、すぐ送り直しても断られやすいので、少し待つ。
	// 待って送り直すのは、1投稿につき1回まで。その後は、どの理由で断られても終える。
	waited := isRateLimitError(err)
	if waited {
		if waitErr := sleepContext(ctx, rateLimitRetryWait); waitErr != nil {
			return fmt.Errorf("post live chat message: %w: %w", waitErr, err)
		}
	}

	// 2回目の試行
	slog.Warn("first post failed; retrying", logging.ErrorClassAttrs("post_failed", err)...)
	result, err = post()
	if result == postSucceeded {
		slog.Info("second post succeeded!")
		return nil
	}
	if result == postGaveUp {
		return nil
	}
	if stopsRetryingWrite(ctx, err) || waited {
		return fmt.Errorf("post live chat message: %w", err)
	}

	if isRateLimitError(err) {
		slog.Warn("second post failed; retrying after a wait", logging.ErrorClassAttrs("post_failed", err)...)
		if waitErr := sleepContext(ctx, rateLimitRetryWait); waitErr != nil {
			return fmt.Errorf("post live chat message: %w: %w", waitErr, err)
		}
	} else {
		slog.Warn("second post failed; refreshing live chat id", logging.ErrorClassAttrs("post_failed", err)...)

		// live chat idが変わっている可能性があるため、更新して再試行
		if err := b.refreshLiveChatID(ctx); err != nil {
			return err
		}
	}

	// 3回目の試行
	result, err = post()
	switch result {
	case postSucceeded:
		slog.Info("third post succeeded!")
		return nil
	case postGaveUp:
		return nil
	}
	// 最終的な失敗の ERROR ログや知らせは、呼び出し元（MessageToLiveChat）が1件だけ出す。
	slog.Warn("third post failed", logging.ErrorClassAttrs("post_failed", err)...)
	return err
}

// withContextError は、通信が ctx の期限切れやキャンセルで終わったのに err に表れていないとき、その理由を err に加える。
// YouTube のクライアントは、エラー応答のヘッダーの後に本文が止まると、期限切れを捨てて HTTP のエラーだけを返す。
// そのままでは、最後まで届いたエラー応答と見分けられず、送り直してしまう。ctx は、その通信 1 回分のものを渡す。
func withContextError(ctx context.Context, err error) error {
	ctxErr := ctx.Err()
	if ctxErr == nil || errors.Is(err, ctxErr) {
		return err
	}
	return fmt.Errorf("%w: %w", ctxErr, err)
}

// stopsRetryingWrite は、投稿やブロックの失敗のあと、再試行も live chat id の更新もせずに終えるかを返す。
// 呼び出し元の ctx が終わっていれば、再試行しても失敗するだけである。通信の期限切れ（writeTimeout）なら、
// YouTube が受け付けたか分からないので、同じ返信を二重に投稿しないよう再試行しない。
// 1日の割り当てを使い切っているなら、日付が変わるまで何度送っても断られ、ほかの発言の処理を待たせるだけである。
func stopsRetryingWrite(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || isQuotaExceededError(err)
}

// sleepContext は、d だけ待つ。その前に ctx が終われば、待つのをやめて理由を返す。
func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait before retrying: %w", ctx.Err())
	}
}

func handleLiveChatEndedPostFailure(ctx context.Context, err error) bool {
	if !isLiveChatEndedError(err) {
		return false
	}

	RecordPostSkipped(ctx)
	slog.Warn("post skipped because live chat ended", logging.ErrorClassAttrs("live_chat_ended", err)...)
	return true
}

// tryPostMessage 指定されたLiveChatIDでメッセージを1回だけ、期限つきで送信する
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
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	_, err := insertCall.Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("insert live chat message: %w", withContextError(ctx, err))
	}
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

// savedLiveChatIDOtherThan は、保存されている live chat id が usedID（失敗したリクエストで実際に使った ID）と違うときだけ、それを返す。
// 居座り防止のように投稿だけをする Bot は、受信側が先に切り替わりに気づいて別の ID を保存していても、自分では気づけない。
// 現在の ID ではなく usedID と比べるのは、リクエストの途中で別の goroutine が ID を更新していても、再投稿を省かないため。
func (b *YoutubeLiveChatBot) savedLiveChatIDOtherThan(ctx context.Context, usedID string) (string, bool) {
	if b.FirestoreController == nil || ctx.Err() != nil {
		return "", false
	}
	saved, err := b.FirestoreController.ReadLiveChatPosition(ctx)
	if err != nil {
		slog.WarnContext(ctx, "failed to read the saved live chat id", logging.ErrorClassAttrs("read_failed", err)...)
		return "", false
	}
	if saved.LiveChatID == "" || saved.LiveChatID == usedID {
		return "", false
	}
	return saved.LiveChatID, true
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

// updateLiveChatID LiveChatIDを更新する。保存されている ID から変わるときは、前のチャットの取得位置も一緒に破棄する。
func (b *YoutubeLiveChatBot) updateLiveChatID(ctx context.Context, newLiveChatID string) error {
	slog.Info("new live chat id: " + newLiveChatID)
	if err := b.FirestoreController.SwitchLiveChat(ctx, newLiveChatID); err != nil {
		return fmt.Errorf("persist live chat ID: %w", err)
	}
	b.setLiveChatID(newLiveChatID)
	return nil
}

// BanUser 指定したユーザー（Youtubeチャンネル）をブロックする。
// 期限切れのエラーは、ブロックできたか分からないことを表す。待ち時間を1回分に抑えるため再試行せず、
// 呼び出し元が利用者のチャンネル ID をオーナーへ知らせて、手動で確かめられるようにする。
func (b *YoutubeLiveChatBot) BanUser(ctx context.Context, userID string) error {
	// 1回目の試行
	err := b.tryBanUser(ctx, userID, b.currentLiveChatID())
	if err == nil {
		return nil
	}

	slog.Error("first ban request failed", logging.ErrorClassAttrs("ban_failed", err)...)
	if stopsRetryingWrite(ctx, err) {
		return fmt.Errorf("ban user: %w", err)
	}

	// live chat idが変わっている可能性があるため、更新して再試行
	if err := b.refreshLiveChatID(ctx); err != nil {
		return err
	}

	// 2回目の試行（更新されたLiveChatIDで）
	if err := b.tryBanUser(ctx, userID, b.currentLiveChatID()); err != nil {
		slog.Error("second ban request failed", logging.ErrorClassAttrs("ban_failed", err)...)
		return err
	}

	return nil
}

// tryBanUser 指定されたLiveChatIDでユーザーを1回だけ、期限つきでブロックする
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

	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	_, err := insertCall.Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("insert live chat ban: %w", withContextError(ctx, err))
	}
	return nil
}
