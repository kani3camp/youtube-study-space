package youtubebot

import (
	"encoding/json"
	"fmt"
	"log/slog"

	"google.golang.org/api/youtube/v3"
)

// FormatFanFundingEventMessage は、支援の発言（メンバー加入・スーパーチャットなど）をオーナーへ知らせる文を作る。
//
// 文には LiveChatMessage 全体を JSON で載せる。表示名・チャンネル ID・プロフィール画像・コメントも含まれるため、
// 載る情報を変えるときは、YouTube API の保存期間の決まりと運用を含めて
// docs/privacy/bot-discord-notification-inventory.md も合わせて更新する。
func FormatFanFundingEventMessage(chat *youtube.LiveChatMessage) string {
	eventJSON, err := json.MarshalIndent(chat, "", "  ")
	if err != nil {
		slog.Warn("failed to marshal fan funding event", "error", err)
		eventJSON = []byte(chat.Id)
	}
	return fmt.Sprintf("Fan funding event:\n```%s```", eventJSON)
}
