package utils

import (
	"time"

	"app.modules/core/timeutil"
)

// DailyUpdateRankPoint 日次処理で、利用者の連続状態（連続して利用中か、その状態がいつ始まったか）を更新する。
// 前日0時〜24時に入室していたら連続中、そうでなければ休み中とする。
//
// isInRoom の扱いは LastActiveAt と同じ。
//
// この処理はRPを変えない（RPの仕組みは廃止済み）。
func DailyUpdateRankPoint(
	isContinuousActive bool,
	currentActivityStateStarted time.Time,
	lastEntered, lastExited time.Time,
	isInRoom bool,
	jstNow time.Time,
) (bool, time.Time) {
	yesterdayDate := jstNow.AddDate(0, 0, -1)
	lastActiveAt := LastActiveAt(lastEntered, lastExited, isInRoom, jstNow)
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

// NeedsSeatToTellPresence は、入室と退室の時刻だけでは、いま入室中かを決められない利用者かを返す。
// 席の移動は、前の席の退室と次の席への入室を同じ時刻で記録する。退室した利用者の記録も同じ時刻になりうるため、
// 両方が同じ時刻なら、実際の席を調べる必要がある。どちらの記録もない利用者は、入室していない。
func NeedsSeatToTellPresence(lastEntered, lastExited time.Time) bool {
	return !lastEntered.IsZero() && lastEntered.Equal(lastExited)
}

// LastActiveAt 最近activeだった日時。現在を含む。
// isInRoom は、いま席があるか。NeedsSeatToTellPresence が true の利用者だけに使い、それ以外では無視する。
func LastActiveAt(lastEntered, lastExited time.Time, isInRoom bool, now time.Time) time.Time {
	if NeedsSeatToTellPresence(lastEntered, lastExited) {
		if isInRoom {
			return now
		}
		return lastExited
	}
	if lastEntered.After(lastExited) {
		return now
	}
	return lastExited
}
