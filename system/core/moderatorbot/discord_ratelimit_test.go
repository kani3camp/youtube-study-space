package moderatorbot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeDiscord は、最初の rateLimited 回だけ retry_after 秒の 429 を返し、そのあとは投稿を受け付ける偽の Discord。
type fakeDiscord struct {
	requests    atomic.Int32
	rateLimited int32
	retryAfter  string
}

func startFakeDiscord(t *testing.T, fake *fakeDiscord) *DiscordBot {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if fake.requests.Add(1) <= fake.rateLimited {
			w.WriteHeader(http.StatusTooManyRequests)
			_, err := w.Write([]byte(`{"message":"You are being rate limited.","retry_after":` + fake.retryAfter + `,"global":false}`))
			assert.NoError(t, err)
			return
		}
		_, err := w.Write([]byte(`{"id":"1","channel_id":"synthetic-channel","content":"ok"}`))
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	previous := discordgo.EndpointChannels
	discordgo.EndpointChannels = server.URL + "/channels/"
	t.Cleanup(func() { discordgo.EndpointChannels = previous })

	bot, err := NewDiscordBot("synthetic-token", "synthetic-channel", "")
	require.NoError(t, err)
	return bot
}

// 期限より長い retry_after が返っても、期限（または取り消し）で戻る。期限のあとに送信を重ねない。
func TestDiscordBotSendMessageReturnsAtDeadlineEvenIfRetryAfterIsLonger(t *testing.T) {
	tests := map[string]func() (context.Context, context.CancelFunc){
		"期限": func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 300*time.Millisecond)
		},
		"取り消し": func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(300*time.Millisecond, cancel)
			return ctx, cancel
		},
	}
	for name, newCtx := range tests {
		t.Run(name, func(t *testing.T) {
			fake := &fakeDiscord{rateLimited: 100, retryAfter: "70.0"}
			bot := startFakeDiscord(t, fake)
			ctx, cancel := newCtx()
			defer cancel()

			start := time.Now()
			err := bot.SendMessage(ctx, "message")

			require.Error(t, err)
			assert.Less(t, time.Since(start), 5*time.Second)
			assert.LessOrEqual(t, fake.requests.Load(), int32(2), "待ちの間に、再度送らない")
			time.Sleep(100 * time.Millisecond)
			assert.LessOrEqual(t, fake.requests.Load(), int32(2), "戻ったあとに、送信が始まらない")
		})
	}
}

// 期限内に終わる retry_after なら、待って再試行して届く。
func TestDiscordBotSendMessageRetriesWithinDeadline(t *testing.T) {
	fake := &fakeDiscord{rateLimited: 1, retryAfter: "0.05"}
	bot := startFakeDiscord(t, fake)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	require.NoError(t, bot.SendMessage(ctx, "message"))

	assert.Equal(t, int32(2), fake.requests.Load())
}

// 期限のない通知は、今までどおり discordgo の自動の再試行で、429 のあとも届く。
func TestDiscordBotSendMessageWithoutDeadlineKeepsAutomaticRetry(t *testing.T) {
	fake := &fakeDiscord{rateLimited: 1, retryAfter: "0.05"}
	bot := startFakeDiscord(t, fake)

	require.NoError(t, bot.SendMessage(context.Background(), "message"))

	assert.Equal(t, int32(2), fake.requests.Load())
}
