package youtubebot

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	"google.golang.org/api/youtube/v3"

	"app.modules/core/repository"
	mockrepository "app.modules/core/repository/mocks"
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
	// hangInBody は、ヘッダーと本文の途中まで返し、残りを返さない。
	hangInBody := func(statusCode int, partialBody string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(statusCode)
			writeResponseBody(t, w, "%s", partialBody)
			assert.NoError(t, http.NewResponseController(w).Flush())
			<-r.Context().Done()
		}
	}
	const partialChatEnded = `{"error":{"code":403,"errors":[{"reason":"liveChatEnded"}],`
	first, second, third := strings.Repeat("a", MaxLiveChatMessageLength), strings.Repeat("b", MaxLiveChatMessageLength), "c"
	postMessage := func(message string) func(context.Context, *YoutubeLiveChatBot) error {
		return func(ctx context.Context, bot *YoutubeLiveChatBot) error { return bot.PostMessage(ctx, message) }
	}
	postOnce := func(ctx context.Context, bot *YoutubeLiveChatBot) error {
		return bot.PostMessageOnce(ctx, "live-chat-id", "welcome")
	}
	banUser := func(ctx context.Context, bot *YoutubeLiveChatBot) error { return bot.BanUser(ctx, "user-id") }

	for _, tt := range []struct {
		name      string
		responses []http.HandlerFunc // リクエストの順の応答。これより多いリクエストは失敗にする
		write     func(ctx context.Context, bot *YoutubeLiveChatBot) error
		want      []string // YouTube が受け取ったリクエスト
		wantCode  int      // エラーに残る HTTP の状態。応答のヘッダーが届いていなければ0
	}{
		{"返信の応答がない", []http.HandlerFunc{hang}, postMessage("hello"), []string{"hello"}, 0},
		{"返信の成功の応答が本文で止まる", []http.HandlerFunc{hangInBody(200, "{")}, postMessage("hello"), []string{"hello"}, 0},
		{"返信の500の応答が本文で止まる", []http.HandlerFunc{hangInBody(500, "")}, postMessage("hello"), []string{"hello"}, 500},
		{"返信の429の応答が本文で止まる", []http.HandlerFunc{hangInBody(429, "")}, postMessage("hello"), []string{"hello"}, 429},
		{"返信の401の応答が本文で止まる", []http.HandlerFunc{hangInBody(401, "")}, postMessage("hello"), []string{"hello"}, 401},
		{"配信の終了らしい403の応答が本文で止まる", []http.HandlerFunc{hangInBody(403, partialChatEnded)}, postMessage("hello"), []string{"hello"}, 403},
		{"エラー応答の後の再試行で応答がない", []http.HandlerFunc{respondError, hang}, postMessage("hello"), []string{"hello", "hello"}, 0},
		{"エラー応答の後の再試行で500の応答が本文で止まる", []http.HandlerFunc{respondError, hangInBody(500, "")}, postMessage("hello"), []string{"hello", "hello"}, 500},
		{"分割した返信の途中で応答がない", []http.HandlerFunc{respondOK, hang}, postMessage(first + second + third), []string{first, second}, 0},
		{"分割した返信の途中で500の応答が本文で止まる", []http.HandlerFunc{respondOK, hangInBody(500, "")}, postMessage(first + second + third), []string{first, second}, 500},
		{"新規メンバーへの案内の応答がない", []http.HandlerFunc{hang}, postOnce, []string{"welcome"}, 0},
		{"新規メンバーへの案内で、配信の終了らしい403の応答が本文で止まる", []http.HandlerFunc{hangInBody(403, partialChatEnded)}, postOnce, []string{"welcome"}, 403},
		{"ブロックの応答がない", []http.HandlerFunc{hang}, banUser, []string{"ban user-id"}, 0},
		{"ブロックの500の応答が本文で止まる", []http.HandlerFunc{hangInBody(500, "")}, banUser, []string{"ban user-id"}, 500},
		{"ブロックの403の応答が本文で止まる", []http.HandlerFunc{hangInBody(403, partialChatEnded)}, banUser, []string{"ban user-id"}, 403},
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
				// 別の配信に切り替わっていても、期限切れの後は切り替え先へ送り直さない。
				store := mockrepository.NewMockRepository(gomock.NewController(t))
				store.EXPECT().ReadLiveChatPosition(gomock.Any()).Return(repository.LiveChatPosition{LiveChatID: "switched-chat"}, nil).AnyTimes()
				bot := &YoutubeLiveChatBot{LiveChatID: "live-chat-id", BotYoutubeService: service, ChannelYoutubeService: service, FirestoreController: store}
				started := time.Now()

				err := tt.write(t.Context(), bot)

				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Equal(t, writeTimeout, time.Since(started))
				assert.Equal(t, tt.want, got)
				var apiErr *googleapi.Error
				if errors.As(err, &apiErr) {
					assert.Equal(t, tt.wantCode, apiErr.Code)
				} else {
					assert.Zero(t, tt.wantCode, "元のエラーが失われている: %v", err)
				}
			})
		})
	}
}

// 認証トークンの更新の応答が本文で止まったときも、更新の期限で戻り、更新も投稿も繰り返さない。
func TestPostMessageGivesUpWhenTokenRefreshHangsInErrorBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []string
		server := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = append(got, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
			assert.NoError(t, http.NewResponseController(w).Flush())
			<-r.Context().Done()
		}))
		transport := server.Client().Transport
		refreshCtx := context.WithValue(t.Context(), oauth2.HTTPClient, &http.Client{Transport: transport, Timeout: defaultReadTimeout})
		tokens := newOAuthConfig("client-id", "client-secret", server.URL+"/token").TokenSource(refreshCtx, &oauth2.Token{RefreshToken: "refresh-token"})
		service, err := youtube.NewService(t.Context(), option.WithEndpoint(server.URL+"/"),
			option.WithHTTPClient(&http.Client{Transport: &oauth2.Transport{Source: tokens, Base: transport}}))
		require.NoError(t, err)
		bot := &YoutubeLiveChatBot{LiveChatID: "live-chat-id", BotYoutubeService: service, ChannelYoutubeService: service}
		started := time.Now()

		err = bot.PostMessage(t.Context(), "hello")

		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, defaultReadTimeout, time.Since(started))
		assert.Equal(t, []string{"/token"}, got)
	})
}

// エラー応答の本文を待つ間に呼び出し元がキャンセルしたときは、期限切れではなくキャンセルとして返し、送り直さない。
func TestWritesKeepCancellationWhileReadingErrorBody(t *testing.T) {
	for name, write := range map[string]func(context.Context, *YoutubeLiveChatBot) error{
		"返信":   func(ctx context.Context, bot *YoutubeLiveChatBot) error { return bot.PostMessage(ctx, "hello") },
		"ブロック": func(ctx context.Context, bot *YoutubeLiveChatBot) error { return bot.BanUser(ctx, "user-id") },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				requests := 0
				server := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests++
					w.WriteHeader(http.StatusInternalServerError)
					assert.NoError(t, http.NewResponseController(w).Flush())
					<-r.Context().Done()
				}))
				server.Client() // URL は最初の Client で決まる
				service := newTestYouTubeService(t, server)
				bot := &YoutubeLiveChatBot{LiveChatID: "live-chat-id", BotYoutubeService: service, ChannelYoutubeService: service}
				ctx, cancel := context.WithCancel(t.Context())
				time.AfterFunc(time.Second, cancel)

				err := write(ctx, bot)

				require.ErrorIs(t, err, context.Canceled)
				require.NotErrorIs(t, err, context.DeadlineExceeded)
				var apiErr *googleapi.Error
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, http.StatusInternalServerError, apiErr.Code)
				assert.Equal(t, 1, requests)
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
