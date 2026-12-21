package workspaceapp

import (
	"context"
	"crypto/sha256"
	"time"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/utils"
)

type sourceLiveChatIDKey struct{}

// WithSourceLiveChatID は、発言を取得したチャットの ID を処理に渡す。
func WithSourceLiveChatID(ctx context.Context, liveChatID string) context.Context {
	return context.WithValue(ctx, sourceLiveChatIDKey{}, liveChatID)
}

// replyFirstChatWelcome は、利用者の新規登録が確定した発言にだけ呼ぶ。
// 案内の欠落は許容し、発言元のチャットへの投稿を最大1回試みる。
func (app *WorkspaceApp) replyFirstChatWelcome(ctx context.Context) {
	liveChatID, ok := ctx.Value(sourceLiveChatIDKey{}).(string)
	if !ok || liveChatID == "" || app.ProcessedUserIsModeratorOrOwner {
		return
	}
	if !firstChatWelcomeTarget(app.ProcessedUserID) {
		return
	}
	if !app.firstChatWelcomes.TryAcquire(app.ProcessedUserID, app.currentTime()) {
		return
	}
	ctx = withReplyKind(ctx, "初めての発言への案内")
	reply := i18nmsg.CommonSir(app.ProcessedUserDisplayName) + i18nmsg.HintFirstChatWelcome(utils.InCommand, utils.OutCommand)
	app.sendLiveChatReply(ctx, reply, func(ctx context.Context, message string) error {
		postCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return app.LiveChatBot.PostMessageOnce(postCtx, liveChatID, message)
	})
}

// firstChatWelcomeTarget は、利用者 ID（YouTube のチャンネル ID）で、初めての発言への案内を出す組かを決める。
// SHA-256 の先頭の 1 バイトが偶数の人に出し、奇数の人には出さない。誰に出したかは保存せず、
// BigQuery では MOD(TO_CODE_POINTS(SHA256(user_id))[OFFSET(0)], 2) = 0 で同じ組を再現できる。
//
// 案内の効果を、出さない組と比べて測るための一時的な分け方。比べる期間を終え、全員に出すか案内をやめるかを
// 決めたら、この関数と呼び出しを外す。
func firstChatWelcomeTarget(userID string) bool {
	sum := sha256.Sum256([]byte(userID))
	return sum[0]%2 == 0
}
