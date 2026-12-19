package guardians

import (
	"fmt"
	"log/slog"
	"time"

	"app.modules/core/repository"
)

const (
	// botQuietThreshold は、Bot の最後の記録がこれより古ければ、動いていないとみなす長さ。
	// ふだんの記録は数秒から十数秒おきで、発言の多いページの処理でも1、2分で進む。
	botQuietThreshold = 2 * time.Minute
	// botStoppedConfirmDuration は、動いていない Bot を知らせ始めるまでに続くのを待つ長さ。配信中に止まると、最後の記録から約10分で知らせる。
	// Bot の入れ替えの数分と、取得に失敗した Bot の最長5分の再試行の待ちより長くする。
	// 配信を先に始めてから Bot を起動するときも、配信が始まってからこの長さだけ待つ。
	botStoppedConfirmDuration = 8 * time.Minute
	// botUnusedAfter 以上前の記録しかなければ、Bot を動かしていない環境（DEV での画面だけのテスト配信など）とみなし、
	// 新しくは知らせ始めない。すでに数え始めた停止は、これを過ぎても知らせ続ける。
	botUnusedAfter = 24 * time.Hour
)

// trackBot は、配信中に Bot が動いていないことを state に記録し、時期が来ていれば知らせる通知を pending に足す。
// この回に見つけたなら true を返す。
func (checker *LiveStreamChecker) trackBot(
	state *repository.LiveStreamWatchStateDoc, pending *[]pendingNotice, result CheckResult, now time.Time,
) bool {
	activeAt, notice := checker.credentials.BotActiveAt, &state.BotStopped
	quiet := now.Sub(activeAt)
	if !isEmpty(*notice) && activeAt.After(notice.Since) && quiet >= botQuietThreshold {
		// 停止を数え始めた後に Bot が動いていた（監視の記録の保存が欠けた回があったときなど）。その停止は終わっているので、
		// 知らせていたら復旧を知らせ、まだ動いていなければ、最後に動いた時刻から数え直す。
		trackRecovery(state, botStoppedField, pending, botRecoveryMessage(*notice, activeAt))
	}
	switch {
	case activeAt.IsZero(): // 記録を残す版の Bot を、まだ動かしていない
		*notice = repository.LiveStreamWatchNotice{}
	case quiet < botQuietThreshold:
		trackRecovery(state, botStoppedField, pending, botRecoveryMessage(*notice, now))
	case noBroadcastConfirmed(*state, now):
		// 配信していない間は Bot が止まっていてもよい。次に配信が始まったら、始めから数え直す。
		*notice = repository.LiveStreamWatchNotice{}
	case result.problem == problemNoBroadcast:
		// 配信の切り替えや一時的な取得漏れかもしれないので、枠がないと確定するまで前の回の記録を保つ。
	case isEmpty(*notice) && quiet >= botUnusedAfter:
	case notice.Count == 0 && !isEmpty(*notice) && quiet < botQuietThreshold+botStoppedConfirmDuration:
		// 初報は、最後に動いてから botQuietThreshold+botStoppedConfirmDuration たつまで送らない。
		slog.Warn("bot is not active", "problem", string(problemBotStopped), "lastActiveAt", activeAt)
	default:
		// 確認に失敗した回も、配信していないと分かっていなければ数える。監視の不調で Bot の停止を隠さないため。
		// NOTE: Check のログと同じ理由で、ERROR にしない。
		slog.Warn("bot is not active", "problem", string(problemBotStopped), "lastActiveAt", activeAt)
		return trackProblem(state, botStoppedField, pending, botStoppedConfirmDuration, checker.botResult(now), now)
	}
	return false
}

// botOverdue は、監視の記録を使えないときに、Bot の最後の記録だけから、停止を知らせる時期かを返す。
func (checker *LiveStreamChecker) botOverdue(now time.Time) bool {
	activeAt := checker.credentials.BotActiveAt
	quiet := now.Sub(activeAt)
	return !activeAt.IsZero() && quiet >= botQuietThreshold+botStoppedConfirmDuration && quiet < botUnusedAfter
}

func (checker *LiveStreamChecker) botResult(now time.Time) CheckResult {
	activeAt := checker.credentials.BotActiveAt
	return CheckResult{
		problem: problemBotStopped,
		description: fmt.Sprintf("Bot が止まっているようです。最後に動いてから%sたちました（%s）。視聴者は入室も退室もできません。"+
			"配信用 PC で Bot の画面を開き、止まっていれば起動し直してください。"+
			"動いているように見えるときは、PC がインターネットにつながっているかを確かめ、Bot を一度止めてから起動し直してください",
			formatDuration(now.Sub(activeAt)), formatJST(activeAt)),
	}
}

// botRecoveryMessage は、Bot が resumedAt に動き始めたことを知らせる文を返す。
func botRecoveryMessage(notice repository.LiveStreamWatchNotice, resumedAt time.Time) string {
	return fmt.Sprintf("配信監視: Bot がまた動き始めました。止まっていた時間は約%sです（%sごろから%sまで）。",
		formatDuration(resumedAt.Sub(notice.Since)), formatJST(notice.Since), formatJST(resumedAt))
}
