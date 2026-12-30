package workspaceapp

import (
	"context"
	"log/slog"
	"time"

	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/internal/logging"
)

// firstChatWelcomeCountsEnd は、初めての発言への案内の件数の記録を止める時刻（日本時間の 2027-03-01 の終わり）。
//
// 案内を全員に出すかやめるかを決めたら、組分け（firstChatWelcomeTarget）と一緒に、このファイルと呼び出し、
// repository の AddFirstChatWelcomeCounts を外し、Firestore の文書も消す。
// 数えるものと読み方は docs/development/first-chat-welcome-counts.md にある。
var firstChatWelcomeCountsEnd = time.Date(2027, time.March, 2, 0, 0, 0, 0, timeutil.JapanLocation())

const (
	// firstChatWelcomeCountsTimeout は、件数の書き込み1回の期限。
	firstChatWelcomeCountsTimeout = 3 * time.Second
	// firstChatWelcomeEntryWindow は、登録した後の初めての入室を数える長さ。ちょうどこの長さの入室も数える。
	firstChatWelcomeEntryWindow = 24 * time.Hour
)

// firstChatWelcomeCounts は、1ずつ足す項目を、日本時間の日付（2006-01-02）ごとに並べたもの。
//
// NOTE: 残してよいのは日ごとの合計だけ。利用者の ID・名前・ID のハッシュ・時刻を、ここにもログにも入れない。
type firstChatWelcomeCounts map[string][]string

func (counts firstChatWelcomeCounts) add(at time.Time, items ...string) {
	day := at.In(timeutil.JapanLocation()).Format(time.DateOnly)
	counts[day] = append(counts[day], items...)
}

// recordFirstChatWelcomeCounts は、件数を別の goroutine で1回だけ書き込む。チャットの処理は待たせず、書けなければその分は欠ける。
// トランザクションの再試行で二重に数えないよう、確定して返信した後に呼ぶ。
func (app *WorkspaceApp) recordFirstChatWelcomeCounts(ctx context.Context, counts firstChatWelcomeCounts) {
	write := app.addFirstChatWelcomeCounts
	if write == nil || len(counts) == 0 || !app.currentTime().Before(firstChatWelcomeCountsEnd) {
		return
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		ctx, cancel := context.WithTimeout(ctx, firstChatWelcomeCountsTimeout)
		defer cancel()
		if err := write(ctx, counts); err != nil {
			slog.WarnContext(ctx, "failed to record first chat welcome counts", logging.ErrorClassAttrs("first_chat_welcome_counts_failed", err)...)
		}
	}()
}

// firstEntryCounts は、処理中の本人が enteredAt に新しく入室したときに足す件数を返す。初めての入室でなければ空。
// user は、入室を書き込む前に読んだ利用者の文書。
func (app *WorkspaceApp) firstEntryCounts(user repository.UserDoc, enteredAt time.Time) firstChatWelcomeCounts {
	if !user.LastEntered.IsZero() {
		return nil
	}
	counts := firstChatWelcomeCounts{}
	counts.add(enteredAt, repository.FirstEntriesCount)
	// 登録した発言での入室は、案内を見る機会がなかったので、組ごとの数に入れない。
	if app.processedUserJustRegistered || app.ProcessedUserIsModeratorOrOwner ||
		enteredAt.After(user.RegistrationDate.Add(firstChatWelcomeEntryWindow)) {
		return counts
	}
	item := repository.WelcomeHoldoutEnteredCount
	if firstChatWelcomeTarget(app.ProcessedUserID) {
		item = repository.WelcomeTargetEnteredCount
	}
	counts.add(user.RegistrationDate, item)
	return counts
}
