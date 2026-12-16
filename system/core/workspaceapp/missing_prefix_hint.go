package workspaceapp

import (
	"context"
	"strconv"
	"time"

	"app.modules/core/hintjudge"
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/utils"
)

const (
	// missingPrefixHintUserInterval は、同じ人に案内を返す最短の間隔。件数だけを数える試験機能（hintjudge）と同じ規則を共有する。
	missingPrefixHintUserInterval = hintjudge.ReplyUserInterval
	// missingPrefixHintGlobalInterval は、誰に対してであっても案内を返す最短の間隔。
	// 複数人が続けて付け忘れても、チャットが案内で埋まらないようにする。
	missingPrefixHintGlobalInterval = hintjudge.ReplyGlobalInterval
)

// missingPrefixHintLimiter は案内の返信頻度を制限する。状態はメモリ上だけに持ち、再起動で消える。
//
// ProcessMessage は ProcessedUser* などの共有状態を書き換えるため、1つの WorkspaceApp に対して
// 直列に呼ぶ前提（cmd/youtube-bot のポーリングループ）であり、この型も排他しない。
// 全体の最短間隔があるため、保持する利用者は直近 missingPrefixHintUserInterval の間に高々
// missingPrefixHintUserInterval / missingPrefixHintGlobalInterval 人で、件数は増え続けない。
type missingPrefixHintLimiter struct {
	lastByUser map[string]time.Time
	lastAny    time.Time
}

// tryAcquire は、userID に案内を返してよければ記録して true を返す。返さない場合は何も記録しない。
func (l *missingPrefixHintLimiter) tryAcquire(userID string, now time.Time) bool {
	if !l.lastAny.IsZero() && now.Sub(l.lastAny) < missingPrefixHintGlobalInterval {
		return false
	}
	if last, ok := l.lastByUser[userID]; ok && now.Sub(last) < missingPrefixHintUserInterval {
		return false
	}

	if l.lastByUser == nil {
		l.lastByUser = make(map[string]time.Time)
	}
	for id, last := range l.lastByUser {
		if now.Sub(last) >= missingPrefixHintUserInterval {
			delete(l.lastByUser, id)
		}
	}
	l.lastByUser[userID] = now
	l.lastAny = now
	return true
}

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

	if !app.missingPrefixHints.tryAcquire(app.ProcessedUserID, app.currentTime()) {
		return true
	}
	app.MessageToLiveChat(ctx, i18nmsg.CommonSir(app.ProcessedUserDisplayName)+text)
	return true
}
