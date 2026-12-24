package youtubebot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/youtube/v3"
)

// 投稿とブロックは、応答が返らなければ writeTimeout で期限切れとして戻る。YouTube には届いていることがあるので、
// 同じ内容を送り直さず、live chat id の更新にも進まない。
func TestWritesGiveUpWithoutResendingAfterTimeout(t *testing.T) {
	respondOK := func(w http.ResponseWriter, _ *http.Request) { writeResponseBody(t, w, `{}`) }
	respondError := func(w http.ResponseWriter, _ *http.Request) {
		writeGoogleAPIError(t, w, http.StatusInternalServerError, "backendError")
	}
	// hang は、受け取ったまま応答しない。接続は生きたままにする。
	hang := func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	hangAfterHeader := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		assert.NoError(t, http.NewResponseController(w).Flush())
		<-r.Context().Done()
	}
	first, second, third := strings.Repeat("a", MaxLiveChatMessageLength), strings.Repeat("b", MaxLiveChatMessageLength), "c"
	postMessage := func(message string) func(context.Context, *YoutubeLiveChatBot) error {
		return func(ctx context.Context, bot *YoutubeLiveChatBot) error { return bot.PostMessage(ctx, message) }
	}

	for _, tt := range []struct {
		name      string
		responses []http.HandlerFunc // リクエストの順の応答。これより多いリクエストは失敗にする
		write     func(ctx context.Context, bot *YoutubeLiveChatBot) error
		want      []string // YouTube が受け取ったリクエスト
	}{
		{"返信の応答がない", []http.HandlerFunc{hang}, postMessage("hello"), []string{"hello"}},
		{"返信の応答がヘッダーで止まる", []http.HandlerFunc{hangAfterHeader}, postMessage("hello"), []string{"hello"}},
		{"エラー応答の後の再試行で応答がない", []http.HandlerFunc{respondError, hang}, postMessage("hello"), []string{"hello", "hello"}},
		{"分割した返信の途中で応答がない", []http.HandlerFunc{respondOK, hang}, postMessage(first + second + third), []string{first, second}},
		{"新規メンバーへの案内の応答がない", []http.HandlerFunc{hang}, func(ctx context.Context, bot *YoutubeLiveChatBot) error {
			return bot.PostMessageOnce(ctx, "live-chat-id", "welcome")
		}, []string{"welcome"}},
		{"ブロックの応答がない", []http.HandlerFunc{hang}, func(ctx context.Context, bot *YoutubeLiveChatBot) error {
			return bot.BanUser(ctx, "user-id")
		}, []string{"ban user-id"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var got []string
				server := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					got = append(got, readWriteRequest(t, r))
					if !assert.LessOrEqual(t, len(got), len(tt.responses), "余分なリクエスト: %s %s", r.Method, r.URL.Path) {
						respondError(w, r)
						return
					}
					tt.responses[len(got)-1](w, r)
				}))
				server.Client() // URL は最初の Client で決まる
				service := newTestYouTubeService(t, server)
				bot := &YoutubeLiveChatBot{LiveChatID: "live-chat-id", BotYoutubeService: service, ChannelYoutubeService: service}
				started := time.Now()

				err := tt.write(t.Context(), bot)

				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Equal(t, writeTimeout, time.Since(started))
				assert.Equal(t, tt.want, got)
			})
		})
	}
}

// readWriteRequest は、投稿なら本文、ブロックなら対象、それ以外なら method とパスを返す。
func readWriteRequest(t *testing.T, r *http.Request) string {
	t.Helper()
	switch r.Method + " " + r.URL.Path {
	case "POST /youtube/v3/liveChat/messages":
		var message youtube.LiveChatMessage
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&message))
		return message.Snippet.TextMessageDetails.MessageText
	case "POST /youtube/v3/liveChat/bans":
		var ban youtube.LiveChatBan
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&ban))
		return "ban " + ban.Snippet.BannedUserDetails.ChannelId
	default:
		return r.Method + " " + r.URL.Path
	}
}
