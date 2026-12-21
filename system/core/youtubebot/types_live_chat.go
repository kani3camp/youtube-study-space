package youtubebot

import (
	"context"
	"sync"
	"time"

	"google.golang.org/api/youtube/v3"

	"app.modules/core/repository"
)

type LiveChatBot interface {
	ListMessages(ctx context.Context, position repository.LiveChatPosition) (LiveChatPage, error)
	PostMessage(ctx context.Context, message string) error
	PostMessageOnce(ctx context.Context, liveChatID, message string) error
	BanUser(ctx context.Context, userID string) error
}

// LiveChatPage は、1回の取得の結果。
type LiveChatPage struct {
	Messages []*youtube.LiveChatMessage
	// Next は次の取得位置。配信が切り替わっていたら、LiveChatID は渡した取得位置のものと異なる。
	Next                  repository.LiveChatPosition
	PollingIntervalMillis int
	// SkippedMessages は、処理済みか分からないため Messages に入れなかった発言の数。
	SkippedMessages int
}

type YoutubeLiveChatBot struct {
	// LiveChatID は、更新と読み取りが別の goroutine になりうるので、currentLiveChatID / setLiveChatID を通して扱う。
	LiveChatID            string
	liveChatIDMu          sync.RWMutex
	ChannelYoutubeService *youtube.Service
	BotYoutubeService     *youtube.Service
	FirestoreController   repository.Repository

	// readTimeout は、チャットの取得と配信の一覧取得 1 回あたりの期限。ゼロなら defaultReadTimeout を使う（テストで短くするための注入点）。
	readTimeout time.Duration
}
