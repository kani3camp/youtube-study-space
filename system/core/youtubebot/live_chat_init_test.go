package youtubebot

import (
	"errors"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

// 渡された認証情報だけで作り、Firestore から読み直さない。チャンネル用と Bot 用は、それぞれ自分の認証情報でトークンを更新する。
func TestNewYoutubeLiveChatBot_UsesGivenCredentialsWithoutReadingFirestore(t *testing.T) {
	errStop := errors.New("synthetic token failure")
	var mu sync.Mutex
	var refreshes [][3]string
	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	// トークンの更新で必ず止め、外部へ通信しない。
	http.DefaultTransport = roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		if !assert.NoError(t, request.ParseForm()) {
			return nil, errStop
		}
		assert.Equal(t, googleTokenURL, request.URL.String())
		refreshes = append(refreshes, [3]string{request.PostForm.Get("client_id"), request.PostForm.Get("client_secret"), request.PostForm.Get("refresh_token")})
		return nil, errStop
	})
	// 期待を1つも置かないので、Firestore を使うとテストが失敗する。
	controller := mock_repository.NewMockRepository(gomock.NewController(t))

	liveChatBot, err := NewYoutubeLiveChatBot(repository.CredentialsConfigDoc{
		YoutubeLiveChatID:          "live-chat-id",
		YoutubeChannelClientID:     "channel-id",
		YoutubeChannelClientSecret: "channel-secret",
		YoutubeChannelRefreshToken: "channel-refresh",
		YoutubeBotClientID:         "bot-id",
		YoutubeBotClientSecret:     "bot-secret",
		YoutubeBotRefreshToken:     "bot-refresh",
	}, controller, t.Context())

	require.NoError(t, err)
	bot, ok := liveChatBot.(*YoutubeLiveChatBot)
	require.True(t, ok)
	assert.Equal(t, "live-chat-id", bot.LiveChatID)
	assert.Empty(t, refreshes, "作るだけでは通信しない")

	_, err = bot.ChannelYoutubeService.LiveBroadcasts.List([]string{"id"}).Do()
	require.ErrorIs(t, err, errStop)
	_, err = bot.BotYoutubeService.LiveBroadcasts.List([]string{"id"}).Do()
	require.ErrorIs(t, err, errStop)
	assert.Equal(t, [][3]string{
		{"channel-id", "channel-secret", "channel-refresh"},
		{"bot-id", "bot-secret", "bot-refresh"},
	}, refreshes)
}
