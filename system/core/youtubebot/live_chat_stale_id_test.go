package youtubebot

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	repositorypkg "app.modules/core/repository"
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
	repository.EXPECT().SwitchLiveChat(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id string) error {
			storedMu.Lock()
			defer storedMu.Unlock()
			stored = id
			return nil
		}).AnyTimes()
	var reads atomic.Int32
	repository.EXPECT().ReadLiveChatPosition(gomock.Any()).DoAndReturn(func(context.Context) (repositorypkg.LiveChatPosition, error) {
		reads.Add(1)
		storedMu.Lock()
		defer storedMu.Unlock()
		return repositorypkg.LiveChatPosition{LiveChatID: stored}, nil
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

// live chat id の更新と投稿が別の goroutine から同時に起きても、データ競合せず、どの投稿も届き、重複しない（-race で確かめる）。
func TestPostMessageConcurrentWithLiveChatIDUpdates(t *testing.T) {
	server := newLiveChatServer(t, "id-b", "id-b")
	service := newTestYouTubeService(t, server.Server)
	ctrl := gomock.NewController(t)
	repository := mock_repository.NewMockRepository(ctrl)
	repository.EXPECT().ReadLiveChatPosition(gomock.Any()).Return(repositorypkg.LiveChatPosition{LiveChatID: "id-b"}, nil).AnyTimes()
	repository.EXPECT().SwitchLiveChat(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	bot := &YoutubeLiveChatBot{LiveChatID: "id-a", ChannelYoutubeService: service, BotYoutubeService: service, FirestoreController: repository}
	captureSlog(t)

	const posters, postsEach = 8, 5
	var wg sync.WaitGroup
	for range posters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range postsEach {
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

	accepted := 0
	for _, id := range server.postedIDs() {
		if id == "id-b" {
			accepted++
		}
	}
	assert.Equal(t, posters*postsEach, accepted, "どの投稿も、新しい ID でちょうど1回届く")
}

// 1回目が一時的なエラー、2回目が「チャットは終了している」でも、その間に別の Bot が保存した新しい ID に追従して届く。
func TestPostMessageFollowsSavedIDWhenSecondPostIsLiveChatEnded(t *testing.T) {
	var mu sync.Mutex
	var posted []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		var message struct {
			Snippet struct {
				LiveChatID string `json:"liveChatId"`
			} `json:"snippet"`
		}
		assert.NoError(t, json.Unmarshal(body, &message))
		mu.Lock()
		posted = append(posted, message.Snippet.LiveChatID)
		n := len(posted)
		mu.Unlock()
		switch {
		case n == 1:
			writeGoogleAPIError(t, w, http.StatusInternalServerError, "backendError")
		case message.Snippet.LiveChatID == "old-id":
			writeGoogleAPIError(t, w, http.StatusForbidden, "liveChatEnded")
		default:
			w.Header().Set("Content-Type", "application/json")
			writeResponseBody(t, w, `{}`)
		}
	}))
	t.Cleanup(server.Close)
	service := newTestYouTubeService(t, server)
	ctrl := gomock.NewController(t)
	repository := mock_repository.NewMockRepository(ctrl)
	repository.EXPECT().ReadLiveChatPosition(gomock.Any()).Return(repositorypkg.LiveChatPosition{LiveChatID: "new-id"}, nil).Times(1)
	bot := &YoutubeLiveChatBot{LiveChatID: "old-id", ChannelYoutubeService: service, BotYoutubeService: service, FirestoreController: repository}
	logs := captureSlog(t)

	require.NoError(t, bot.postMessage(context.Background(), "席を移動しました"))

	assert.Equal(t, []string{"old-id", "old-id", "new-id"}, posted)
	assert.Equal(t, "new-id", bot.currentLiveChatID())
	assert.False(t, hasLogLevel(readLogEntries(t, logs), "ERROR"))
}

// 新しい ID への追従は、1回の投稿につき1回まで。保存された ID が毎回変わっても、投稿し直しを重ねない。
func TestPostMessageFollowsSavedIDOnlyOnce(t *testing.T) {
	server := newLiveChatServer(t, "never", "never")
	service := newTestYouTubeService(t, server.Server)
	ctrl := gomock.NewController(t)
	repository := mock_repository.NewMockRepository(ctrl)
	repository.EXPECT().ReadLiveChatPosition(gomock.Any()).Return(repositorypkg.LiveChatPosition{LiveChatID: "saved-id"}, nil).Times(1)
	bot := &YoutubeLiveChatBot{LiveChatID: "old-id", ChannelYoutubeService: service, BotYoutubeService: service, FirestoreController: repository}
	logs := captureSlog(t)

	require.NoError(t, bot.postMessage(context.Background(), "hello"))

	assert.Equal(t, []string{"old-id", "saved-id"}, server.postedIDs())
	assert.False(t, hasLogLevel(readLogEntries(t, logs), "ERROR"))
}

// 比べる対象は、失敗したリクエストで実際に使った ID。リクエストの途中で別の goroutine が ID を新しくしていても、投稿し直す。
func TestPostMessageComparesWithTheIDUsedByTheFailedRequest(t *testing.T) {
	var bot *YoutubeLiveChatBot
	var mu sync.Mutex
	var posted []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		var message struct {
			Snippet struct {
				LiveChatID string `json:"liveChatId"`
			} `json:"snippet"`
		}
		assert.NoError(t, json.Unmarshal(body, &message))
		mu.Lock()
		posted = append(posted, message.Snippet.LiveChatID)
		mu.Unlock()
		if message.Snippet.LiveChatID == "old-id" {
			bot.setLiveChatID("new-id") // この投稿が断られる前に、別の Bot の更新を取り込んだ別の goroutine が ID を新しくする
			writeGoogleAPIError(t, w, http.StatusForbidden, "liveChatEnded")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		writeResponseBody(t, w, `{}`)
	}))
	t.Cleanup(server.Close)
	service := newTestYouTubeService(t, server)
	ctrl := gomock.NewController(t)
	repository := mock_repository.NewMockRepository(ctrl)
	repository.EXPECT().ReadLiveChatPosition(gomock.Any()).Return(repositorypkg.LiveChatPosition{LiveChatID: "new-id"}, nil).Times(1)
	bot = &YoutubeLiveChatBot{LiveChatID: "old-id", ChannelYoutubeService: service, BotYoutubeService: service, FirestoreController: repository}
	captureSlog(t)

	require.NoError(t, bot.postMessage(context.Background(), "hello"))

	assert.Equal(t, []string{"old-id", "new-id"}, posted, "断られたのは古い ID への投稿なので、新しい ID で投稿し直す")
}
