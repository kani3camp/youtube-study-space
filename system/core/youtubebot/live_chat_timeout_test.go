package youtubebot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"

	"app.modules/core/repository"
)

const testReadTimeout = 50 * time.Millisecond

// newHangingServer は、リクエストを受けても応答しないサーバーを返す。クライアントが切断するか、テストが終わると handler も終わる。
func newHangingServer(t *testing.T, requests *atomic.Int32) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() {
		close(release)
		server.Close()
	})
	return server
}

// チャットの取得は、応答が返らなくても期限で失敗として戻る。
// ライブチャット ID の更新（別の API 呼び出し）には進まず、同じ取得位置からの再試行を呼び出し元に任せる。
func TestListMessagesFailsWhenServerNeverResponds(t *testing.T) {
	var requests atomic.Int32
	server := newHangingServer(t, &requests)
	bot := &YoutubeLiveChatBot{
		LiveChatID:        "live-chat-id",
		BotYoutubeService: newTestYouTubeService(t, server),
		readTimeout:       testReadTimeout,
	}

	started := time.Now()
	page, err := bot.ListMessages(context.Background(), repository.LiveChatPosition{LiveChatID: "live-chat-id", PageToken: "saved-token"})

	require.ErrorIs(t, err, context.DeadlineExceeded)
	var apiErr *googleapi.Error
	assert.NotErrorAs(t, err, &apiErr, "通信の失敗として返し、API のエラー応答とは区別する")
	assert.Zero(t, page)
	assert.Equal(t, int32(1), requests.Load(), "期限切れで取得を繰り返したり、ID の更新に進んだりしない")
	assert.Less(t, time.Since(started), 5*time.Second)
}

// 配信の一覧取得は 1 回ごとに期限が付き、応答が返らなくても 2 回の試行のあとで失敗として戻る。
func TestFetchActiveBroadcastsFailsWhenServerNeverResponds(t *testing.T) {
	var requests atomic.Int32
	server := newHangingServer(t, &requests)
	bot := &YoutubeLiveChatBot{
		ChannelYoutubeService: newTestYouTubeService(t, server),
		readTimeout:           testReadTimeout,
	}

	_, err := bot.fetchActiveBroadcasts(context.Background())

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, int32(2), requests.Load(), "既存の再試行（2回）がそれぞれ期限つきで行われる")
}

// 呼び出し元がすでに期限切れなら、取得系の期限は呼び出し元より延ばさない。
func TestListMessagesKeepsCallerDeadline(t *testing.T) {
	var requests atomic.Int32
	server := newHangingServer(t, &requests)
	bot := &YoutubeLiveChatBot{
		LiveChatID:        "live-chat-id",
		BotYoutubeService: newTestYouTubeService(t, server),
		readTimeout:       time.Minute,
	}
	ctx, cancel := context.WithTimeout(context.Background(), testReadTimeout)
	defer cancel()

	_, err := bot.ListMessages(ctx, repository.LiveChatPosition{LiveChatID: "live-chat-id", PageToken: "saved-token"})

	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// 認証トークンの更新通信も、応答が返らなければ期限で失敗する。
func TestTokenSourceContextBoundsTokenRefresh(t *testing.T) {
	var requests atomic.Int32
	server := newHangingServer(t, &requests)
	config := newOAuthConfig("client-id", "client-secret", server.URL+"/token")
	tokenSource := config.TokenSource(
		tokenSourceContext(context.Background(), testReadTimeout),
		&oauth2.Token{TokenType: "Bearer", RefreshToken: "refresh-token"},
	)

	started := time.Now()
	_, err := tokenSource.Token()

	require.Error(t, err)
	assert.Equal(t, int32(1), requests.Load(), "認証方式の自動判定による再試行で、期限の2倍かからない")
	assert.Less(t, time.Since(started), 5*time.Second)
}
