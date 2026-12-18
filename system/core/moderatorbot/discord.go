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
)

type DiscordBot struct {
	session       *discordgo.Session
	textChannelID string
}

func NewDiscordBot(token string, textChannelID string) (*DiscordBot, error) {
	session, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, fmt.Errorf("create Discord session: %w", err)
	}

	// HTTPクライアントにタイムアウトを設定
	// NOTE: リクエストには呼び出し元のcontextも渡すが、期限のないcontextで呼ばれても待ち続けないよう、HTTPクライアントレベルでも上限を設ける
	session.Client = &http.Client{
		Timeout: discordHTTPTimeout,
	}

	return &DiscordBot{
		session:       session,
		textChannelID: textChannelID,
	}, nil
}

// maxRateLimitRetries は、期限つきの送信で、レート制限（HTTP 429）のあとに再試行する回数の上限。
const maxRateLimitRetries = 5

// SendMessage は、チャンネルへメッセージを送る。
//
// ctx に期限や取り消しがなければ、discordgo の既定の動きのまま、レート制限（HTTP 429）の待ちを自動で再試行する。
// ctx が取り消せる（期限つきを含む）ときは、ctx が終わった時点で、429 の待ちと送信枠の待ちの途中でも必ず戻る。
// discordgo は、429 の retry_after と送信枠の待ちを ctx を見ずに time.Sleep で待つため、再試行は自前で行い、
// 待ち全体を別の goroutine に置いて ctx の終了と競わせる。
//
// NOTE: 戻ったあとも goroutine は待ちが終わるまで残るが、送信の要求は ctx を渡して作るため、ctx の終了後に始まる送信は
// 必ず失敗し、あとから届いて二重になることはない。戻る瞬間に送信が済んでいた場合だけ、届いたのに失敗を返し得る。
func (bot *DiscordBot) SendMessage(ctx context.Context, message string) error {
	// Message bodies may contain raw YouTube chat/user data. Log only the
	// delivery event so process logs do not become a second long-lived copy.
	slog.InfoContext(ctx, "sending a message to Discord")
	if ctx.Done() == nil {
		return bot.send(ctx, message)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("in bot.session.ChannelMessageSend: %w", context.Cause(ctx))
	}

	result := make(chan error, 1) // 戻ったあとの goroutine が送信を待たないよう、バッファを持たせる
	go func() { result <- bot.sendRetryingWithin(ctx, message) }()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return fmt.Errorf("in bot.session.ChannelMessageSend: %w", context.Cause(ctx))
	}
}

func (bot *DiscordBot) send(ctx context.Context, message string, options ...discordgo.RequestOption) error {
	options = append([]discordgo.RequestOption{discordgo.WithContext(ctx)}, options...)
	if _, err := bot.session.ChannelMessageSend(bot.textChannelID, message, options...); err != nil {
		return fmt.Errorf("in bot.session.ChannelMessageSend: %w", err)
	}
	return nil
}

// sendRetryingWithin は、429 の待ちを ctx と競わせながら、上限まで再試行して送る。
// retry_after が ctx の期限までに終わらないと分かれば、待たずにレート制限のエラーを返す。
func (bot *DiscordBot) sendRetryingWithin(ctx context.Context, message string) error {
	for retries := 0; ; retries++ {
		err := bot.send(ctx, message, discordgo.WithRetryOnRatelimit(false))
		var rateLimit *discordgo.RateLimitError
		if err == nil || !errors.As(err, &rateLimit) || retries >= maxRateLimitRetries || ctx.Err() != nil {
			return err
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < rateLimit.RetryAfter {
			return err
		}
		timer := time.NewTimer(rateLimit.RetryAfter)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("in bot.session.ChannelMessageSend: %w", context.Cause(ctx))
		}
	}
}

func (bot *DiscordBot) SendMessageWithError(ctx context.Context, message string, err error) error {
	message += ":\n" + fmt.Sprintf("%+v", err)
	return bot.SendMessage(ctx, message)
}
