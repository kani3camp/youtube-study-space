package utils

import (
	"errors"
	"fmt"
	"time"

	"app.modules/core/timeutil"
)

const (
	RankPointLowerLimit = 0
	RankPointUpperLimit = 99_999
)

// CalcNewRPExitRoom calculates the newly added rank points when a user leaves a room.
func CalcNewRPExitRoom(
	netStudyDuration time.Duration,
	isWorkNameSet bool,
	yesterdayContinuedActive bool,
	currentStateStarted time.Time,
	lastActiveAt time.Time,
	previousRankPoint int,
) (int, error) {
	basePoint := int(netStudyDuration.Minutes())

	var workNameSetMagnification float64          // 作業内容設定倍率
	var continuousActiveDaysMagnification float64 // 連続入室日数倍率
	var rankMagnification float64                 // ランクによる倍率

	if isWorkNameSet {
		workNameSetMagnification = 1.1
	} else {
		workNameSetMagnification = 1
	}

	continuousActiveDays, err := CalcContinuousActiveDays(yesterdayContinuedActive, currentStateStarted, lastActiveAt)
	if err != nil {
		return 0, fmt.Errorf("in CalcContinuousActiveDays: %w", err)
	}
	continuousActiveDaysMagnification = 1 + 0.01*float64(continuousActiveDays)
	if continuousActiveDaysMagnification > 2 {
		continuousActiveDaysMagnification = 2
	}

	rankMagnification = MagnificationByRP(previousRankPoint)

	addedRP := int(float64(basePoint) * workNameSetMagnification * continuousActiveDaysMagnification * rankMagnification)

	return ApplyRPRange(previousRankPoint + addedRP), nil
}

// DailyUpdateRankPoint 日次処理で、利用者の連続状態（連続して利用中か、その状態がいつ始まったか）を更新する。
// 前日0時〜24時に入室していたら連続中、そうでなければ休み中とする。
//
// 休んだ日数に応じたRPの減点は行わない（廃止済み）。RPを変える処理は退室時の加点だけである。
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

// CalcContinuousActiveDays 連続アクティブn日目のとき、n-1を返す。
func CalcContinuousActiveDays(yesterdayContinuedActive bool, currentStateStarted time.Time, lastActiveAt time.Time) (int, error) {
	jstNow := timeutil.JstNow()

	// 未来の日付がある場合はエラー
	if currentStateStarted.After(jstNow) || lastActiveAt.After(jstNow) {
		return 0, errors.New("currentStateStarted.After(jstNow) is true or lastActiveAt.After(jstNow) is true")
	}

	// 昨日非アクティブだった時点で現在の連続アクティブ日数は0。
	if !yesterdayContinuedActive {
		return 0, nil
	}

	startDate0AM := time.Date(currentStateStarted.Year(), currentStateStarted.Month(), currentStateStarted.Day(),
		0, 0, 0, 0, timeutil.JapanLocation())
	if timeutil.DateEqualJST(lastActiveAt, jstNow) {
		return int(jstNow.Sub(startDate0AM).Hours() / 24), nil
	} else { // 今日はまだ入室してないが、今日非アクティブとは断定できない。昨日までの連続日数を返す。
		yesterday := time.Date(jstNow.Year(), jstNow.Month(), jstNow.Day()-1, 0, 0, 0, 0, timeutil.JapanLocation())
		return int(yesterday.Sub(startDate0AM).Hours() / 24), nil
	}
}

func ApplyRPRange(rp int) int {
	if rp < RankPointLowerLimit {
		return RankPointLowerLimit
	} else if rp > RankPointUpperLimit {
		return RankPointUpperLimit
	}
	return rp
}

// MagnificationByRP RPから倍率を求める。
func MagnificationByRP(rp int) float64 {
	if rp < 1e4 {
		return 1
	} else if rp < 2e4 {
		return 1
	} else if rp < 3e4 {
		return 0.95
	} else if rp < 4e4 {
		return 0.9
	} else if rp < 5e4 {
		return 0.8
	} else if rp < 6e4 {
		return 0.7
	} else if rp < 7e4 {
		return 0.6
	} else if rp < 8e4 {
		return 0.5
	} else if rp < 9e4 {
		return 0.4
	} else {
		return 0.3
	}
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
