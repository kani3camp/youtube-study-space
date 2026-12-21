package workspaceapp

import (
	"context"
	"strconv"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/utils"
)

// replyMissingPrefixHint は、`!` を付け忘れたコマンドらしい発言に正しい書き方を案内する。
// 発言はコマンドとして実行せず、座席の状態も変えない。案内の対象でない発言や、
// 返信頻度の制限に掛かった発言には何もしない。発言の本文はログに出さない。
// 返す値は、ルールが案内の対象と判定したか（返信頻度の制限に掛かって返信しなかった場合も true）。
func (app *WorkspaceApp) replyMissingPrefixHint(ctx context.Context, commandString string) (matchedRule bool) {
	hint := utils.DetectMissingPrefixHint(utils.FormatStringToParse(commandString))

	var text string
	switch hint.Kind {
	case utils.MissingPrefixHintAddPrefix:
		text = i18nmsg.HintAddPrefix(hint.Example)
	case utils.MissingPrefixHintSeatOrAnySeat:
		text = i18nmsg.HintInSeatNumber(utils.CommandPrefix+strconv.Itoa(hint.SeatID), utils.InCommand)
	default:
		return false
	}

	if !app.missingPrefixHints.TryAcquire(app.ProcessedUserID, app.currentTime()) {
		return true
	}
	app.MessageToLiveChat(withReplyKind(ctx, "!の付け忘れの案内"), i18nmsg.CommonSir(app.ProcessedUserDisplayName)+text)
	return true
}
