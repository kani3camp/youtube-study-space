package utils

import (
	"time"

	"app.modules/core/timeutil"
)

// ContinuousActiveDayNumber は、連続して利用している状態（is-continuous-active が true）の利用者について、
// now が連続の何日目かを返す。状態が始まった日（stateStartedAt の日本時間の日付）が1日目で、翌日が2日目になる。
//
// 日数は日本時間の日付の差で数える。経過時間を24時間で割ると、23:00に始まった連続を翌日の1:00に数えたとき
// 2日目のはずが1日目になるため、時刻は見ない。
// stateStartedAt が now より後の日付（時計のずれなど）でも、1日目を下回らない。
func ContinuousActiveDayNumber(stateStartedAt, now time.Time) int {
	loc := timeutil.JapanLocation()
	startedDate := stateStartedAt.In(loc)
	nowDate := now.In(loc)
	// 暦の日付を UTC の0時へそろえてから引くと、夏時間のない日本時間では常に24時間の整数倍になる。
	startedDay := time.Date(startedDate.Year(), startedDate.Month(), startedDate.Day(), 0, 0, 0, 0, time.UTC)
	nowDay := time.Date(nowDate.Year(), nowDate.Month(), nowDate.Day(), 0, 0, 0, 0, time.UTC)
	days := int(nowDay.Sub(startedDay).Hours() / 24)
	if days < 0 {
		return 1
	}
	return days + 1
}
