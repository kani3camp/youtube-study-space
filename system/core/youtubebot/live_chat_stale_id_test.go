package youtubebot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	mock_repository "app.modules/core/repository/mocks"
)

// liveChatServer は、liveChatId が acceptID の投稿だけ受け付け、それ以外は「チャットは終了している」と断る。
// 投稿に使われた ID を、順に記録する。
type liveChatServer struct {
	*httptest.Server
	mu     sync.Mutex
	posted []string
}

func newLiveChatServer(t *testing.T, acceptID string, broadcastID string) *liveChatServer {
	t.Helper()
	s := &liveChatServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/youtube/v3/liveChat/messages":
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			var message struct {
				Snippet struct {
					LiveChatID string `json:"liveChatId"`
				} `json:"snippet"`
			}
			assert.NoError(t, json.Unmarshal(body, &message))
			s.mu.Lock()
			s.posted = append(s.posted, message.Snippet.LiveChatID)
			s.mu.Unlock()
			if message.Snippet.LiveChatID != acceptID {
				writeGoogleAPIError(t, w, http.StatusForbidden, "liveChatEnded")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			writeResponseBody(t, w, `{}`)
		case "/youtube/v3/liveBroadcasts":
			w.Header().Set("Content-Type", "application/json")
			writeResponseBody(t, w, `{"items":[{"snippet":{"liveChatId":"%s"}}]}`, broadcastID)
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *liveChatServer) postedIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.posted...)
}

// 別の Bot が live chat id を更新したあと、こちらの投稿は、保存されている新しい ID で届く。
// 読む側の Bot が refreshLiveChatID で更新し、居座り防止の Bot（別の YoutubeLiveChatBot）が古い ID を持ったまま投稿する場面。
func TestPostMessageUsesLiveChatIDUpdatedByAnotherBot(t *testing.T) {
	server := newLiveChatServer(t, "new-id", "new-id")
	service := newTestYouTubeService(t, server.Server)

	ctrl := gomock.NewController(t)
	var storedMu sync.Mutex
	stored := "old-id"
	repository := mock_repository.NewMockRepository(ctrl)
	repository.EXPECT().UpdateLiveChatID(gomock.Any(), nil, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ any, id string) error {
			storedMu.Lock()
			defer storedMu.Unlock()
			stored = id
			return nil
		}).AnyTimes()
	var reads atomic.Int32
	repository.EXPECT().ReadLiveChatID(gomock.Any(), nil).DoAndReturn(func(context.Context, any) (string, error) {
		reads.Add(1)
		storedMu.Lock()
		defer storedMu.Unlock()
		return stored, nil
	}).AnyTimes()

	reader := &YoutubeLiveChatBot{LiveChatID: "old-id", ChannelYoutubeService: service, BotYoutubeService: service, FirestoreController: repository}
	sitter := &YoutubeLiveChatBot{LiveChatID: "old-id", ChannelYoutubeService: service, BotYoutubeService: service, FirestoreController: repository}
	logs := captureSlog(t)

	require.NoError(t, reader.refreshLiveChatID(context.Background()))
	require.NoError(t, sitter.postMessage(context.Background(), "席を移動しました"))

	assert.Equal(t, []string{"old-id", "new-id"}, server.postedIDs(), "古い ID で断られたあと、新しい ID で1回だけ投稿し直す")
	assert.Equal(t, "new-id", sitter.currentLiveChatID())
	assert.False(t, hasLogLevel(readLogEntries(t, logs), "ERROR"))

	// 次の投稿は最初から新しい ID。保存された ID を読み直さない。
	readsBefore := reads.Load()
	require.NoError(t, sitter.postMessage(context.Background(), "もう1通"))
	assert.Equal(t, []string{"old-id", "new-id", "new-id"}, server.postedIDs())
	assert.Equal(t, readsBefore, reads.Load())
}

// 配信が本当に終わっている（保存された ID も同じ）ときは、今までどおり1回で黙って諦める。
// YouTube の API はこれ以上呼ばず、エラーも返さない。
func TestPostMessageGivesUpOnceWhenLiveChatReallyEnded(t *testing.T) {
	tests := []struct {
		name      string
		storedID  string
		storedErr error
	}{
		{name: "保存された ID も同じ", storedID: "ended-id"},
		{name: "保存された ID が空", storedID: ""},
		{name: "保存された ID を読めない", storedErr: errors.New("firestore unavailable")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newLiveChatServer(t, "never", "never")
			service := newTestYouTubeService(t, server.Server)
			ctrl := gomock.NewController(t)
			repository := mock_repository.NewMockRepository(ctrl)
			repository.EXPECT().ReadLiveChatID(gomock.Any(), nil).Return(tt.storedID, tt.storedErr).Times(1)
			bot := &YoutubeLiveChatBot{LiveChatID: "ended-id", ChannelYoutubeService: service, BotYoutubeService: service, FirestoreController: repository}
			logs := captureSlog(t)

			err := bot.postMessage(context.Background(), "hello")

			require.NoError(t, err)
			assert.Equal(t, []string{"ended-id"}, server.postedIDs())
			assert.Equal(t, "ended-id", bot.currentLiveChatID())
			entries := readLogEntries(t, logs)
			assert.True(t, hasLogEntry(entries, "WARN", "post skipped because live chat ended"))
			assert.False(t, hasLogLevel(entries, "ERROR"))
		})
	}
}

// 保存された ID も終了と断られたときは、投稿し直しを重ねず、黙って諦める。
func TestPostMessageRetriesOnlyOnceWithStoredLiveChatID(t *testing.T) {
	server := newLiveChatServer(t, "never", "never")
	service := newTestYouTubeService(t, server.Server)
	ctrl := gomock.NewController(t)
	repository := mock_repository.NewMockRepository(ctrl)
	repository.EXPECT().ReadLiveChatID(gomock.Any(), nil).Return("stored-id", nil).Times(1)
	bot := &YoutubeLiveChatBot{LiveChatID: "old-id", ChannelYoutubeService: service, BotYoutubeService: service, FirestoreController: repository}
	logs := captureSlog(t)

	require.NoError(t, bot.postMessage(context.Background(), "hello"))

	assert.Equal(t, []string{"old-id", "stored-id"}, server.postedIDs())
	assert.False(t, hasLogLevel(readLogEntries(t, logs), "ERROR"))
}

// live chat id の更新と投稿が別の goroutine から同時に起きても、データ競合しない（-race で確かめる）。
func TestPostMessageConcurrentWithLiveChatIDUpdates(t *testing.T) {
	server := newLiveChatServer(t, "id-b", "id-b")
	service := newTestYouTubeService(t, server.Server)
	ctrl := gomock.NewController(t)
	repository := mock_repository.NewMockRepository(ctrl)
	repository.EXPECT().ReadLiveChatID(gomock.Any(), nil).Return("id-b", nil).AnyTimes()
	repository.EXPECT().UpdateLiveChatID(gomock.Any(), nil, gomock.Any()).Return(nil).AnyTimes()
	bot := &YoutubeLiveChatBot{LiveChatID: "id-a", ChannelYoutubeService: service, BotYoutubeService: service, FirestoreController: repository}
	captureSlog(t)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 5 {
				assert.NoError(t, bot.postMessage(context.Background(), "hello"))
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 20 {
			assert.NoError(t, bot.updateLiveChatID(context.Background(), "id-b"))
			bot.setLiveChatID("id-a")
		}
	}()
	wg.Wait()
}
