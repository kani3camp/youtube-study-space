package moderatorbot

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 送信リクエストには呼び出し元の context が渡り、キャンセル済みなら送信せずにそのエラーを返す。
func TestDiscordBotSendMessageHonorsContext(t *testing.T) {
	bot, err := NewDiscordBot("synthetic-token", "synthetic-channel")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err = bot.SendMessage(ctx, "message")

	require.ErrorIs(t, err, context.Canceled)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// 回数の制限（429）で待つのは、呼び出し元の期限と、1件の上限の内側だけにする。
func TestDiscordBotSendMessage_RateLimit(t *testing.T) {
	const deadline = 10 * time.Second
	tests := []struct {
		name         string
		withDeadline bool
		retryAfter   time.Duration
		limited      int // 429 を返す回数
		wantErr      bool
		wantRequests int
		wantElapsed  time.Duration
	}{
		{"期限内に解けるなら待って送る", true, 2 * time.Second, 2, false, 3, 4 * time.Second},
		{"期限より長い待ちは、待たずに諦める", true, time.Minute, 1, true, 1, 0},
		{"待ちの合計が期限を超えるなら、超える前に諦める", true, 4 * time.Second, 5, true, 3, 8 * time.Second},
		{"期限がない呼び出しも、解けるまで待って送る", false, 20 * time.Second, 1, false, 2, 20 * time.Second},
		{"期限がない呼び出しも、上限を超える待ちは諦める", false, time.Hour, 1, true, 1, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				bot, err := NewDiscordBot("synthetic-token", "synthetic-channel")
				require.NoError(t, err)
				requests := 0
				bot.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
					requests++
					response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: req}
					// 成功でも失敗でも、次に送れるまでの時間をヘッダーで知らせてくる。
					response.Header.Set("X-RateLimit-Remaining", "0")
					response.Header.Set("X-RateLimit-Reset-After", "3600")
					if requests <= tt.limited {
						response.StatusCode = http.StatusTooManyRequests
						response.Header.Set("Retry-After", strconv.Itoa(int(tt.retryAfter.Seconds())))
						response.Body = io.NopCloser(strings.NewReader(fmt.Sprintf(`{"message":"limited","retry_after":%f}`, tt.retryAfter.Seconds())))
					}
					return response, nil
				})
				ctx := t.Context()
				if tt.withDeadline {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, deadline)
					defer cancel()
				}

				start := time.Now()
				err = bot.SendMessage(ctx, "message")

				if tt.wantErr {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
				assert.Equal(t, tt.wantRequests, requests)
				assert.Equal(t, tt.wantElapsed, time.Since(start))

				// 前の送信で残りの回数を使い切っていても、待ち続けずに次の送信を試す。
				start = time.Now()
				requests = tt.limited
				require.NoError(t, bot.SendMessage(t.Context(), "next"))
				assert.Zero(t, time.Since(start))
			})
		})
	}
}

// Discord の一時的な不調（502）は、次に送れるまでの時間を知らせてきても、待たずにやり直す。
func TestDiscordBotSendMessage_BadGatewayRetriesWithoutWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bot, err := NewDiscordBot("synthetic-token", "synthetic-channel")
		require.NoError(t, err)
		requests := 0
		bot.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requests++
			response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: req}
			if requests == 1 {
				response.StatusCode = http.StatusBadGateway
				response.Header.Set("X-RateLimit-Remaining", "0")
				response.Header.Set("X-RateLimit-Reset-After", "60")
			}
			return response, nil
		})
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()

		start := time.Now()
		require.NoError(t, bot.SendMessage(ctx, "message"))
		assert.Equal(t, 2, requests)
		assert.Zero(t, time.Since(start))
	})
}

func TestDiscordBotSendMessage_StopsWaitingWhenCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bot, err := NewDiscordBot("synthetic-token", "synthetic-channel")
		require.NoError(t, err)
		bot.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusTooManyRequests, Header: http.Header{},
				Body: io.NopCloser(strings.NewReader(`{"message":"limited","retry_after":20}`)), Request: req,
			}, nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, cancel)

		start := time.Now()
		require.ErrorIs(t, bot.SendMessage(ctx, "message"), context.Canceled)
		assert.Equal(t, time.Second, time.Since(start))
	})
}
