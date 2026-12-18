package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"app.modules/core/timeutil"
	"app.modules/internal/logging"
)

const (
	// minimumFailuresToNotify は、オーナーに知らせ始める連続失敗の回数。1回だけの失敗は、すぐの再試行で直る一時的なものとして知らせない。
	minimumFailuresToNotify = 2
	// failureSummaryInterval は、失敗が続いている間のまとめを送る間隔。再試行の間隔は最長で MaxRetryIntervalSeconds（5分）のため、
	// 5分前後では失敗のたびに送るのと変わらない。初報を見落としても1時間のうちに気づけて、一晩続いても20件ほどで収まる長さにする。
	failureSummaryInterval = 30 * time.Minute
)

// fetchFailureNotice は、1種類の取得の連続失敗を数え、オーナーへの通知を初報・間隔をあけたまとめ・復旧だけに絞る。
type fetchFailureNotice struct {
	app  chatApp
	name string // 通知に書く取得の名前
	// impact は、失敗が続く間の影響。空でなければ初報に書く。
	impact string

	count int // 連続して失敗した回数
	// NOTE: 時計が変更されても経過時間がずれないよう、単調時計を持つ time.Now() の値を入れる（timeutil.JstNow() は持たない）。
	since        time.Time
	lastNotified time.Time
}

func (n *fetchFailureNotice) failed(ctx context.Context, err error) {
	now := time.Now()
	n.count++
	if n.count == 1 {
		n.since = now
	}
	slog.WarnContext(ctx, "fetch failed", append(logging.ErrorClassAttrs("fetch_failed", err), "target", n.name, "count", n.count)...)

	var message string
	switch {
	case n.count < minimumFailuresToNotify:
		return
	case n.count == minimumFailuresToNotify:
		message = fmt.Sprintf("%sに%d回続けて失敗しました。%s自動で再試行を続けます。失敗が続く間は約%d分ごとに、復旧したら1回お知らせします。最新のエラー", n.name, n.count, n.impact, int(failureSummaryInterval.Minutes()))
	case now.Sub(n.lastNotified) >= failureSummaryInterval:
		message = fmt.Sprintf("%sに失敗し続けています（%s経過・連続%d回・%sから）。最新のエラー", n.name, failureDuration(now.Sub(n.since)), n.count, formatJST(n.since))
	default:
		return
	}
	// Discord への送信の成否は確かめない。初報が届かなくても、次のまとめか復旧の通知に失敗の始まりの時刻が入る。
	n.lastNotified = now
	n.app.MessageToOwnerWithError(ctx, message, err)
}

// succeeded は、取得が at（time.Now() の値）に成功したことを記録する。失敗を知らせていたときだけ、復旧を1回知らせる。
func (n *fetchFailureNotice) succeeded(ctx context.Context, at time.Time) {
	if n.count >= minimumFailuresToNotify {
		n.app.MessageToOwner(ctx, fmt.Sprintf("%sが復旧しました。失敗していた時間は%sです（%sから%sまで、%d回）。",
			n.name, failureDuration(at.Sub(n.since)), formatJST(n.since), formatJST(at), n.count))
	}
	n.count = 0
}

func formatJST(t time.Time) string {
	return t.In(timeutil.JapanLocation()).Format("1/2 15:04")
}

func failureDuration(d time.Duration) string {
	if d < time.Minute {
		return "1分未満"
	}
	return timeutil.DurationToString(d)
}
