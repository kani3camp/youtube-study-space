package youtubebot

import (
	"context"
	"sync"

	"google.golang.org/api/youtube/v3"

	"app.modules/core/repository"
)

type LiveChatBot interface {
	ListMessages(ctx context.Context, nextPageToken string) ([]*youtube.LiveChatMessage, string, int, error)
	PostMessage(ctx context.Context, message string) error
	BanUser(ctx context.Context, userID string) error
}

type YoutubeLiveChatBot struct {
	// LiveChatID は、更新と読み取りが別の goroutine になりうるので、currentLiveChatID / setLiveChatID を通して扱う。
	LiveChatID            string
	liveChatIDMu          sync.RWMutex
	ChannelYoutubeService *youtube.Service
	BotYoutubeService     *youtube.Service
	FirestoreController   repository.Repository
}
