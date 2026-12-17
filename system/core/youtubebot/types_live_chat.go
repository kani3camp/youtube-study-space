package youtubebot

import (
	"context"
	"time"

	"google.golang.org/api/youtube/v3"

	"app.modules/core/repository"
)

type LiveChatBot interface {
	ListMessages(ctx context.Context, nextPageToken string) ([]*youtube.LiveChatMessage, string, int, error)
	PostMessage(ctx context.Context, message string) error
	BanUser(ctx context.Context, userID string) error
}

type YoutubeLiveChatBot struct {
	LiveChatID            string
	ChannelYoutubeService *youtube.Service
	BotYoutubeService     *youtube.Service
	FirestoreController   repository.Repository

	// readTimeout は、チャットの取得と配信の一覧取得 1 回あたりの期限。ゼロなら defaultReadTimeout を使う（テストで短くするための注入点）。
	readTimeout time.Duration
}
