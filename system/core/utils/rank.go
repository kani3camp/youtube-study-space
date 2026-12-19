package utils

import (
	"time"

	"app.modules/core/timeutil"
)

// DailyUpdateRankPoint 日次処理で、利用者の連続状態（連続して利用中か、その状態がいつ始まったか）を更新する。
// 前日0時〜24時に入室していたら連続中、そうでなければ休み中とする。
//
// この処理はRPを変えない（RPの仕組みは廃止済み）。
func DailyUpdateRankPoint(
	isContinuousActive bool,
	currentActivityStateStarted time.Time,
	lastEntered, lastExited, jstNow time.Time,
) (bool, time.Time) {
	yesterdayDate := jstNow.AddDate(0, 0, -1)
	lastActiveAt := LastActiveAt(lastEntered, lastExited, jstNow)
	// 本日か昨日と同じ日付に入室していたらactive、そうでなければinactive
	if timeutil.DateEqualJST(lastActiveAt, yesterdayDate) || timeutil.DateEqualJST(lastActiveAt, jstNow) {
		isContinuousActive = true
	} else {
		if isContinuousActive {
			currentActivityStateStarted = lastActiveAt
		}
		isContinuousActive = false
	}
	return isContinuousActive, currentActivityStateStarted
}

// LastActiveAt 最近activeだった日時。現在を含む。
func LastActiveAt(lastEntered, lastExited, now time.Time) time.Time {
	if lastEntered.Before(lastExited) {
		return lastExited
	} else if lastEntered.Equal(lastExited) {
		return lastExited
	} else {
		return now
	}
}
