package workspaceapp

import (
	"context"
	"crypto/sha256"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/utils"
)

// replyFirstChatWelcome は、Bot が初めて見た人の、コマンドではない発言に、入室の仕方を 1 回だけ返す。
// 呼び出し元は、この発言の処理で利用者の文書を作った（初めての発言だった）ときだけ呼ぶ。
// オーナー・モデレーター、比較のために案内しない組の人、返信頻度の制限に掛かった発言には何もしない。
// 座席・利用者の状態は変えず、外部へも送らない。発言の本文はログに出さない。
//
// 案内は最大1回で、欠けることを許す。登録が確定した後に Bot が止まった、投稿に失敗した、頻度の制限に掛かった場合も、
// 送り直すための記録を持たず、その人には二度と返さない。この処理から同じ文を PostMessage へ渡すのは1回だけで、
// 二重に出うるのは、YouTube が受け付けた後に応答だけが失われ、共通の投稿処理が再送した場合に限る。
func (app *WorkspaceApp) replyFirstChatWelcome(ctx context.Context) {
	if app.ProcessedUserIsModeratorOrOwner {
		return
	}
	if !firstChatWelcomeTarget(app.ProcessedUserID) {
		return
	}
	if !app.firstChatWelcomes.TryAcquire(app.ProcessedUserID, app.currentTime()) {
		return
	}
	app.MessageToLiveChat(withReplyKind(ctx, "初めての発言への案内"),
		i18nmsg.CommonSir(app.ProcessedUserDisplayName)+i18nmsg.HintFirstChatWelcome(utils.InCommand, utils.OutCommand))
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
