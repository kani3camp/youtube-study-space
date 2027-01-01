package workspaceapp

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
)

// unreadCommandReportTimeout は、件数をオーナーへ知らせる1回の期限。Bot の停止も、この時間だけは送信を待つ。
const unreadCommandReportTimeout = 5 * time.Second

// unreadCommandCount は、まだ一度も座ったことがない人の、読み取れない「!」の発言（「!in数学」など）の、その日の件数。
// ゼロ値で使え、メモリだけに持つ。発言の本文・名前・利用者 ID は持たない。
//
// 読み取れない「!」への案内を作るほど件数があるかを知るための、一時的な数え。1〜2週間数えて、作るかを決めたら、
// このファイルと呼び出し（ProcessMessage と cmd/youtube-bot）を外す。
type unreadCommandCount struct {
	day   time.Time // 数えている日に含まれる時刻
	count int
	// reports は、背景で送っている知らせ。ほかの項目は、発言を1件ずつ処理する goroutine だけが触る。
	reports sync.WaitGroup
}

// countUnreadCommand は、読み取れないコマンドの発言を、対象なら1件と数える。user は、その発言の人の利用者文書。
// now は、同じ発言で reportUnreadCommandsOfPastDay に渡した時刻。処理の途中で0時をまたいでも、前の日の件数に混ぜないためにそろえる。
func (app *WorkspaceApp) countUnreadCommand(commandString string, user repository.UserDoc, now time.Time) {
	if app.ProcessedUserIsModeratorOrOwner || !user.LastEntered.IsZero() || !looksLikeUnreadCommand(commandString) {
		return
	}
	app.unreadCommands.day = now
	app.unreadCommands.count++
}

// looksLikeUnreadCommand は、「!」に文字か数字が続く発言かを返す。「!!」や「!?」のような、記号だけの発言は数えない。
func looksLikeUnreadCommand(commandString string) bool {
	rest, ok := strings.CutPrefix(utils.FormatStringToParse(commandString), utils.CommandPrefix)
	return ok && strings.ContainsFunc(rest, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
}

// reportUnreadCommandsOfPastDay は、数えた日が now の前の日までなら、その日の件数をオーナーへ知らせる。
func (app *WorkspaceApp) reportUnreadCommandsOfPastDay(ctx context.Context, now time.Time) {
	if app.unreadCommands.count > 0 && !timeutil.DateEqualJST(app.unreadCommands.day, now) {
		app.ReportUnreadCommands(ctx)
	}
}

// ReportUnreadCommands は、まだ知らせていない件数があれば、オーナーへの知らせを背景で始め、0 に戻す。送信を待たずに戻る。
// 知らせるのは日付と件数だけ。Bot の停止で件数を失わないよう、発言の処理をすべて終えた後にも呼ぶ。送信に失敗しても送り直さない。
func (app *WorkspaceApp) ReportUnreadCommands(ctx context.Context) {
	if app.unreadCommands.count == 0 {
		return
	}
	message := fmt.Sprintf("【読み取れない「!」の数】%s: %d件（まだ一度も座ったことがない人の発言だけ。返事はしていません）",
		app.unreadCommands.day.In(timeutil.JapanLocation()).Format("2006-01-02"), app.unreadCommands.count)
	app.unreadCommands.count = 0
	app.unreadCommands.reports.Go(func() {
		ctx, cancel := context.WithTimeout(ctx, unreadCommandReportTimeout)
		defer cancel()
		app.MessageToOwner(ctx, message)
	})
}

// WaitUnreadCommandReports は、Bot の停止のときに、背景の知らせが終わるのを unreadCommandReportTimeout まで待つ。
// 送信が期限を過ぎても戻らないときは、待たずに戻る。
func (app *WorkspaceApp) WaitUnreadCommandReports() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.unreadCommands.reports.Wait()
	}()
	select {
	case <-done:
	case <-time.After(unreadCommandReportTimeout):
	}
}
