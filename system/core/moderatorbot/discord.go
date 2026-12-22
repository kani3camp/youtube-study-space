package moderatorbot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/bwmarrin/discordgo"
)

const (
	// discordHTTPTimeout はDiscord APIへのHTTPリクエストのタイムアウト時間
	discordHTTPTimeout = 10 * time.Second
	// maxSendDuration は、回数の制限（429）が解けるのを待つ時間も含めた、送信1件の上限。
	// 発言の処理を長く止めず、Bot の停止の期限（cmd/youtube-bot の drainTimeout）にも収まる長さにする。
	maxSendDuration = 30 * time.Second
	// minRateLimitWait は、待ち時間の書かれていない 429 が続いても、間を空けずに送り直さないための下限。
	minRateLimitWait = 100 * time.Millisecond
)

type DiscordBot struct {
	token         string
	textChannelID string
	label         string
	client        *http.Client
}

// NewDiscordBot は textChannelID へ送る Bot を作る。label は、送るすべての通知の先頭に付ける（EnvironmentLabel で決める）。空なら何も付けない。
func NewDiscordBot(token string, textChannelID string, label string) (*DiscordBot, error) {
	bot := &DiscordBot{
		token:         token,
		textChannelID: textChannelID,
		label:         label,
		// NOTE: リクエストには呼び出し元のcontextも渡すが、期限のないcontextで呼ばれても待ち続けないよう、HTTPクライアントレベルでも上限を設ける
		client: &http.Client{Timeout: discordHTTPTimeout},
	}
	if _, err := bot.newSession(); err != nil {
		return nil, err
	}
	return bot, nil
}

// withoutRateLimitHints は、応答から「次に送れるまでの時間」のヘッダーを除く。
// NOTE: discordgo は、このヘッダーをもとに次の送信や 502 のやり直しの前に time.Sleep で待つ。
// この待ちは context を見ないので、Lambda の期限を超えても戻らない。待つのは SendMessage だけにする。
type withoutRateLimitHints struct{ base http.RoundTripper }

func (t withoutRateLimitHints) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil {
		return nil, err //nolint:wrapcheck // http.Client が期限切れや取り消しを見分けられるよう、そのまま返す
	}
	for _, name := range []string{"X-RateLimit-Remaining", "X-RateLimit-Reset", "X-RateLimit-Reset-After", "X-RateLimit-Global"} {
		resp.Header.Del(name)
	}
	return resp, nil
}

// newSession は、送信1回のための discordgo のセッションを作る。
// 使い回さないのは、同じセッションの別の送信が終わるまで、discordgo が context を見ずに待つため。
func (bot *DiscordBot) newSession() (*discordgo.Session, error) {
	session, err := discordgo.New("Bot " + bot.token)
	if err != nil {
		return nil, fmt.Errorf("create Discord session: %w", err)
	}
	client := *bot.client
	client.Transport = withoutRateLimitHints{base: client.Transport}
	session.Client = &client
	session.ShouldRetryOnRateLimit = false
	return session, nil
}

// SendMessage は message を送る。回数の制限（429）を受けたら、解けるのを待って送り直す。
// 解けるのが ctx の期限か maxSendDuration を過ぎるなら、待たずにエラーを返す。
func (bot *DiscordBot) SendMessage(ctx context.Context, message string) error {
	// Message bodies may contain raw YouTube chat/user data. Log only the
	// delivery event so process logs do not become a second long-lived copy.
	slog.InfoContext(ctx, "sending a message to Discord")
	ctx, cancel := context.WithTimeout(ctx, maxSendDuration)
	defer cancel()
	deadline, _ := ctx.Deadline()
	message = withLabel(bot.label, message)
	for {
		err := bot.send(ctx, message)
		var rateLimit *discordgo.RateLimitError
		if !errors.As(err, &rateLimit) {
			return err
		}
		wait := max(rateLimit.RetryAfter, minRateLimitWait)
		if time.Until(deadline) <= wait {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for Discord rate limit: %w", ctx.Err())
		case <-time.After(wait):
		}
	}
}

func (bot *DiscordBot) send(ctx context.Context, message string) error {
	session, err := bot.newSession()
	if err != nil {
		return err
	}
	_, err = session.ChannelMessageSendComplex(bot.textChannelID, &discordgo.MessageSend{
		Content: message,
		// NOTE: 本文には視聴者の文章が入るため、利用者・役割・全員へのメンションは、どれも通知を鳴らさない。
		AllowedMentions: &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}},
	}, discordgo.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("in session.ChannelMessageSendComplex: %w", err)
	}
	return nil
}

func (bot *DiscordBot) SendMessageWithError(ctx context.Context, message string, err error) error {
	message += ":\n" + fmt.Sprintf("%+v", err)
	return bot.SendMessage(ctx, message)
}
