package youtubebot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	"google.golang.org/api/option"
	"google.golang.org/api/youtube/v3"

	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
)

func TestPostMessageOnceDoesNotRetryAfterAnAmbiguousError(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		var message youtube.LiveChatMessage
		if assert.NoError(t, json.NewDecoder(r.Body).Decode(&message)) && assert.NotNil(t, message.Snippet) {
			assert.Equal(t, "joined-chat", message.Snippet.LiveChatId)
		}
		posts.Add(1)
		writeGoogleAPIError(t, w, http.StatusInternalServerError, "backendError")
	}))
	defer server.Close()

	bot := &YoutubeLiveChatBot{LiveChatID: "switched-chat", BotYoutubeService: newTestYouTubeService(t, server)}
	err := bot.PostMessageOnce(t.Context(), "joined-chat", "welcome")
	assert.Error(t, err)
	assert.Equal(t, int32(1), posts.Load())
}

func TestPostMessageLogsWarnAndSkipsLiveChatEnded(t *testing.T) {
	var insertCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/youtube/v3/liveChat/messages", r.URL.Path)
		insertCount++
		if insertCount == 1 {
			writeGoogleAPIError(t, w, http.StatusInternalServerError, "backendError")
			return
		}
		writeGoogleAPIError(t, w, http.StatusForbidden, "liveChatEnded")
	}))
	defer server.Close()

	service := newTestYouTubeService(t, server)
	bot := &YoutubeLiveChatBot{
		LiveChatID:        "live-chat-id",
		BotYoutubeService: service,
	}
	logs := captureSlog(t)

	err := bot.postMessage(context.Background(), "hello")

	assert.NoError(t, err)
	assert.Equal(t, 2, insertCount)

	entries := readLogEntries(t, logs)
	assert.True(t, hasLogEntry(entries, "WARN", "first post failed; retrying"))
	assert.True(t, hasLogEntry(entries, "WARN", "post skipped because live chat ended"))
	assert.False(t, hasLogLevel(entries, "ERROR"))
}

// 終了したチャットへの投稿は、新しい配信が保存されていなければ（読み取れないときも）1回だけで飛ばす。
func TestPostMessageSkipsRetryWhenFirstPostFailsWithLiveChatEnded(t *testing.T) {
	tests := map[string]struct {
		saved   repository.LiveChatPosition
		readErr error
	}{
		"保存された ID も同じ":   {saved: repository.LiveChatPosition{LiveChatID: "live-chat-id", PageToken: "token"}},
		"保存された ID がない":   {},
		"保存された ID を読めない": {readErr: errors.New("synthetic failure")},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var insertCount int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/youtube/v3/liveChat/messages", r.URL.Path)
				insertCount++
				writeGoogleAPIError(t, w, http.StatusForbidden, "liveChatEnded")
			}))
			defer server.Close()

			store := mock_repository.NewMockRepository(gomock.NewController(t))
			store.EXPECT().ReadLiveChatPosition(gomock.Any()).Return(tt.saved, tt.readErr)
			bot := &YoutubeLiveChatBot{
				LiveChatID:          "live-chat-id",
				BotYoutubeService:   newTestYouTubeService(t, server),
				FirestoreController: store,
			}
			logs := captureSlog(t)

			err := bot.postMessage(context.Background(), "hello")

			assert.NoError(t, err)
			assert.Equal(t, 1, insertCount)
			assert.Equal(t, "live-chat-id", bot.LiveChatID)

			entries := readLogEntries(t, logs)
			assert.True(t, hasLogEntry(entries, "WARN", "post skipped because live chat ended"))
			assert.False(t, hasLogEntry(entries, "WARN", "first post failed; retrying"))
			assert.False(t, hasLogLevel(entries, "ERROR"))
		})
	}
}

// 投稿だけをする Bot（居座り防止）も、ほかの Bot が保存した新しい配信へ移り、案内を1回だけ送る。
func TestPostMessageFollowsStreamSwitchedByAnotherBot(t *testing.T) {
	var postedTo []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/youtube/v3/liveChat/messages", r.URL.Path)
		var posted youtube.LiveChatMessage
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&posted))
		postedTo = append(postedTo, posted.Snippet.LiveChatId)
		if posted.Snippet.LiveChatId == endedChatID {
			writeGoogleAPIError(t, w, http.StatusForbidden, "liveChatEnded")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		writeResponseBody(t, w, `{"id":"posted-message-id"}`)
	}))
	defer server.Close()

	store := mock_repository.NewMockRepository(gomock.NewController(t))
	store.EXPECT().ReadLiveChatPosition(gomock.Any()).Return(repository.LiveChatPosition{LiveChatID: activeChatID, PageToken: "token"}, nil)
	bot := &YoutubeLiveChatBot{
		LiveChatID:          endedChatID,
		BotYoutubeService:   newTestYouTubeService(t, server),
		FirestoreController: store,
	}

	assert.NoError(t, bot.PostMessage(t.Context(), "first"))
	assert.NoError(t, bot.PostMessage(t.Context(), "second"))

	assert.Equal(t, []string{endedChatID, activeChatID, activeChatID}, postedTo, "2件目からは新しい配信へ直接送る")
}

func TestPostMessage_LeavesTheErrorLogOfTheFinalFailureToTheCaller(t *testing.T) {
	var insertCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/youtube/v3/liveChat/messages":
			insertCount++
			writeGoogleAPIError(t, w, http.StatusInternalServerError, "backendError")
		case "/youtube/v3/liveBroadcasts":
			w.Header().Set("Content-Type", "application/json")
			writeResponseBody(t, w, `{"items":[{"snippet":{"liveChatId":"new-live-chat-id"}}]}`)
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	repository := mock_repository.NewMockRepository(ctrl)
	repository.EXPECT().
		SwitchLiveChat(gomock.Any(), "new-live-chat-id").
		Return(nil)

	service := newTestYouTubeService(t, server)
	bot := &YoutubeLiveChatBot{
		LiveChatID:            "old-live-chat-id",
		ChannelYoutubeService: service,
		BotYoutubeService:     service,
		FirestoreController:   repository,
	}
	logs := captureSlog(t)

	err := bot.postMessage(context.Background(), "hello")

	assert.Error(t, err)
	assert.Equal(t, 3, insertCount)
	assert.Equal(t, "new-live-chat-id", bot.LiveChatID)

	entries := readLogEntries(t, logs)
	assert.True(t, hasLogEntry(entries, "WARN", "first post failed; retrying"))
	assert.True(t, hasLogEntry(entries, "WARN", "second post failed; refreshing live chat id"))
	assert.True(t, hasLogEntry(entries, "WARN", "third post failed"))
	assert.False(t, hasLogLevel(entries, "ERROR"))
}

func TestPostMessage_LeavesTheErrorLogOfRefreshFailureToTheCaller(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeGoogleAPIError(t, w, http.StatusInternalServerError, "backendError")
	}))
	defer server.Close()
	service := newTestYouTubeService(t, server)
	bot := &YoutubeLiveChatBot{LiveChatID: "live-chat-id", ChannelYoutubeService: service, BotYoutubeService: service}
	logs := captureSlog(t)

	assert.Error(t, bot.postMessage(context.Background(), "hello"))

	entries := readLogEntries(t, logs)
	assert.True(t, hasLogEntry(entries, "WARN", "first attempt to fetch broadcasts failed"))
	assert.False(t, hasLogLevel(entries, "ERROR"))
}

func TestPostMessageFailureLogsExcludeProviderErrorBody(t *testing.T) {
	const privateBody = "PRIVATE_PROVIDER_BODY_986"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/youtube/v3/liveChat/messages":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			writeResponseBody(t, w, `{"error":{"code":403,"message":"%s","errors":[{"reason":"forbidden","message":"%s"}]}}`, privateBody, privateBody)
		case "/youtube/v3/liveBroadcasts":
			w.Header().Set("Content-Type", "application/json")
			writeResponseBody(t, w, `{"items":[{"snippet":{"liveChatId":"live-chat-id"}}]}`)
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	repository := mock_repository.NewMockRepository(ctrl)
	repository.EXPECT().SwitchLiveChat(gomock.Any(), "live-chat-id").Return(nil)
	service := newTestYouTubeService(t, server)
	bot := &YoutubeLiveChatBot{
		LiveChatID:            "live-chat-id",
		ChannelYoutubeService: service,
		BotYoutubeService:     service,
		FirestoreController:   repository,
	}
	logs := captureSlog(t)

	err := bot.postMessage(context.Background(), "hello")

	assert.Error(t, err)
	assert.NotContains(t, logs.String(), privateBody)
	assert.Contains(t, logs.String(), `"error_code":"forbidden"`)
	assert.Contains(t, logs.String(), `"error_status":403`)
}

// 投稿の見送りは、終了したチャットに送れず、送り直す先もなかったときだけ記録する。
// 保存された新しい配信へ送り直せたときは投稿できているので、見送りにしない（見送りにすると、返信の復旧を知らせなくなる）。
func TestPostMessageRecordsSkipOnlyWhenNotPosted(t *testing.T) {
	tests := map[string]struct {
		liveChatID  string
		saved       *repository.LiveChatPosition // nil は、保存された ID を読まないこと
		wantSkipped bool
	}{
		"配信中のチャットへ投稿できた":     {liveChatID: activeChatID, wantSkipped: false},
		"終了していて、新しい配信もない":    {liveChatID: endedChatID, saved: &repository.LiveChatPosition{LiveChatID: endedChatID}, wantSkipped: true},
		"終了していて、新しい配信へ送り直した": {liveChatID: endedChatID, saved: &repository.LiveChatPosition{LiveChatID: activeChatID}, wantSkipped: false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var posted youtube.LiveChatMessage
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&posted))
				if posted.Snippet.LiveChatId == endedChatID {
					writeGoogleAPIError(t, w, http.StatusForbidden, "liveChatEnded")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				writeResponseBody(t, w, `{"id":"posted-message-id"}`)
			}))
			defer server.Close()
			store := mock_repository.NewMockRepository(gomock.NewController(t))
			if tt.saved != nil {
				store.EXPECT().ReadLiveChatPosition(gomock.Any()).Return(*tt.saved, nil)
			}
			bot := &YoutubeLiveChatBot{LiveChatID: tt.liveChatID, BotYoutubeService: newTestYouTubeService(t, server), FirestoreController: store}

			ctx, recorder := WithPostSkipRecorder(t.Context())
			assert.NoError(t, bot.PostMessage(ctx, "hello"))
			assert.Equal(t, tt.wantSkipped, recorder.Skipped())
		})
	}
}

func TestRefreshLiveChatIDFailureLogsExcludeProviderErrorBody(t *testing.T) {
	const privateBody = "PRIVATE_PROVIDER_BODY_986"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		writeResponseBody(t, w, `{"error":{"code":403,"message":"%s","errors":[{"reason":"quotaExceeded","message":"%s"}]}}`, privateBody, privateBody)
	}))
	defer server.Close()
	service := newTestYouTubeService(t, server)
	bot := &YoutubeLiveChatBot{LiveChatID: "live-chat-id", ChannelYoutubeService: service, BotYoutubeService: service}
	logs := captureSlog(t)

	assert.Error(t, bot.refreshLiveChatID(context.Background()))
	assert.Error(t, bot.BanUser(context.Background(), "user-id"))
	_, listErr := bot.ListMessages(context.Background(), repository.LiveChatPosition{LiveChatID: "live-chat-id", PageToken: "token"})
	assert.Error(t, listErr)

	assert.NotContains(t, logs.String(), privateBody)
	assert.Contains(t, logs.String(), `"error_code":"quotaExceeded"`)
}

func newTestYouTubeService(t *testing.T, server *httptest.Server) *youtube.Service {
	t.Helper()

	service, err := youtube.NewService(
		context.Background(),
		option.WithEndpoint(server.URL+"/"),
		option.WithHTTPClient(server.Client()),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("failed to create YouTube service: %v", err)
	}
	return service
}

func writeGoogleAPIError(t *testing.T, w http.ResponseWriter, statusCode int, reason string) {
	t.Helper()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	writeResponseBody(
		t,
		w,
		`{"error":{"code":%d,"message":"%s","errors":[{"reason":"%s","message":"%s"}]}}`,
		statusCode,
		reason,
		reason,
		reason,
	)
}

func writeResponseBody(t *testing.T, w http.ResponseWriter, format string, args ...any) {
	t.Helper()

	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		t.Fatalf("failed to write response body: %v", err)
	}
}

func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()

	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() {
		slog.SetDefault(old)
	})
	return &buf
}

func readLogEntries(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()

	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	entries := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log output is not valid JSON: %v, output=%s", err, line)
		}
		entries = append(entries, entry)
	}
	return entries
}

func hasLogEntry(entries []map[string]any, level string, message string) bool {
	for _, entry := range entries {
		if entry["level"] == level && entry["msg"] == message {
			return true
		}
	}
	return false
}

func hasLogLevel(entries []map[string]any, level string) bool {
	for _, entry := range entries {
		if entry["level"] == level {
			return true
		}
	}
	return false
}

func TestPostMessageOnceChecksLengthAndRecordsEndedChat(t *testing.T) {
	const chatID = "source-chat"
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		var message youtube.LiveChatMessage
		if assert.NoError(t, json.NewDecoder(r.Body).Decode(&message)) && assert.NotNil(t, message.Snippet) {
			assert.Equal(t, chatID, message.Snippet.LiveChatId)
			assert.Equal(t, strings.Repeat("席", MaxLiveChatMessageLength), message.Snippet.DisplayMessage)
		}
		writeGoogleAPIError(t, w, http.StatusForbidden, "liveChatEnded")
	}))
	t.Cleanup(server.Close)
	bot := &YoutubeLiveChatBot{BotYoutubeService: newTestYouTubeService(t, server)}

	assert.Error(t, bot.PostMessageOnce(t.Context(), chatID, ""))
	assert.Error(t, bot.PostMessageOnce(t.Context(), chatID, strings.Repeat("席", MaxLiveChatMessageLength+1)))
	assert.Zero(t, posts.Load())

	ctx, recorder := WithPostSkipRecorder(t.Context())
	assert.NoError(t, bot.PostMessageOnce(ctx, chatID, strings.Repeat("席", MaxLiveChatMessageLength)))
	assert.True(t, recorder.Skipped())
	assert.Equal(t, int32(1), posts.Load())
}

// 返信の全文は、WithReplyTextLog を通した ctx のときだけ、投稿ごとに1件のログに出る。
func TestPostLogsReplyTextOnlyWhenEnabled(t *testing.T) {
	const reply = "@PRIVATE_DISPLAY_NAME さんが作業を始めました（PRIVATE_WORK_NAME）"
	posts := map[string]func(ctx context.Context, bot *YoutubeLiveChatBot, message string) error{
		"PostMessage": func(ctx context.Context, bot *YoutubeLiveChatBot, message string) error {
			return bot.PostMessage(ctx, message)
		},
		"PostMessageOnce": func(ctx context.Context, bot *YoutubeLiveChatBot, message string) error {
			return bot.PostMessageOnce(ctx, "live-chat-id", message)
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeResponseBody(t, w, `{"id":"posted-message-id"}`)
	}))
	defer server.Close()
	for name, post := range posts {
		t.Run(name, func(t *testing.T) {
			bot := &YoutubeLiveChatBot{LiveChatID: "live-chat-id", BotYoutubeService: newTestYouTubeService(t, server)}
			logs := captureSlog(t)

			assert.NoError(t, post(t.Context(), bot, reply))
			assert.NotContains(t, logs.String(), "PRIVATE_")

			logs.Reset()
			assert.NoError(t, post(WithReplyTextLog(t.Context()), bot, reply))
			entries := readLogEntries(t, logs)
			if assert.Len(t, entries, 1) {
				delete(entries[0], "time")
				assert.Equal(t, map[string]any{"level": "INFO", "msg": "sending a message to Youtube Live.", "message": reply}, entries[0])
			}
		})
	}
}
