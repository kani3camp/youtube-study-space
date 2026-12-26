package utils

import (
	"time"

	"app.modules/core/timeutil"
)

// ContinuousActiveDayNumber は、連続して利用している状態（is-continuous-active が true）の利用者について、
// 連続の何日目までを数えるかを返す。連続していないと分かる場合は 0 を返す。
//
// 状態が始まった日（stateStartedAt の日本時間の日付）が1日目で、翌日が2日目になる。
// 数える終わりの日は、最後に活動した日（lastActiveAt の日本時間の日付）で決める。
//   - 今日なら、今日まで数える。
//   - 昨日なら、昨日まで数える。今日はまだ来ていないだけで、連続が切れたとは言えないため、今日の分は足さない。
//   - それより前なら、連続していない（0）。日次処理が連続の状態を戻していなくても、連続日数を出さない。
//
// この関数は表示のために数えるだけで、保存された連続の状態は直さない。状態を直すのは、日次処理と入室である
// （入室で直す条件は ContinuousActiveLapsed）。
//
// 日数は日本時間の日付の差で数える。経過時間を24時間で割ると、23:00に始まった連続を翌日の1:00に数えたとき
// 2日目のはずが1日目になるため、時刻は見ない。
// stateStartedAt が数える終わりの日より後（時計のずれなど）でも、1日目を下回らない。
func ContinuousActiveDayNumber(stateStartedAt, lastActiveAt, now time.Time) int {
	if ContinuousActiveLapsed(lastActiveAt, now) {
		return 0
	}
	endDay := jstDateAtUTCMidnight(lastActiveAt)
	if today := jstDateAtUTCMidnight(now); endDay.After(today) {
		endDay = today
	}
	days := int(endDay.Sub(jstDateAtUTCMidnight(stateStartedAt)).Hours() / 24)
	if days < 0 {
		return 1
	}
	return days + 1
}

// ContinuousActiveLapsed は、最後に活動した日（lastActiveAt の日本時間の日付）が一昨日以前で、
// 連続が途切れているかを返す。昨日と今日なら途切れていない（今日はまだ来ていないだけかもしれないため）。
// 保存された連続の状態が残っていても、これが true なら、その状態は古い。
func ContinuousActiveLapsed(lastActiveAt, now time.Time) bool {
	today := jstDateAtUTCMidnight(now)
	lastActiveDay := jstDateAtUTCMidnight(lastActiveAt)
	return today.Sub(lastActiveDay) > 24*time.Hour
}

// jstDateAtUTCMidnight は、t の日本時間の暦日を、UTC の0時の時刻に置き換えて返す。
// 日付だけをそろえてから引くと、夏時間のない日本時間では差が常に24時間の整数倍になる。
func jstDateAtUTCMidnight(t time.Time) time.Time {
	jst := t.In(timeutil.JapanLocation())
	return time.Date(jst.Year(), jst.Month(), jst.Day(), 0, 0, 0, 0, time.UTC)
}
