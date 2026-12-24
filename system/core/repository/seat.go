package repository

import (
	"fmt"
	"time"

	"app.modules/core/timeutil"
)

// Equal は2つの座席ドキュメントが同じ状態を表すかを返す。楽観ロックの「スナップショット以降に変更が無いか」の判定に使う。
// 時刻は time.Time.Equal で比較するため、タイムゾーン表現や単調時計の読み値の違いは差分とみなさない。
// SeatDoc にフィールドを追加したときは、この比較にも必ず追加すること（seat_test.go で全フィールドの網羅を検査している）。
func (s SeatDoc) Equal(other SeatDoc) bool {
	return s.SeatID == other.SeatID &&
		s.UserID == other.UserID &&
		s.SessionID == other.SessionID &&
		s.UserDisplayName == other.UserDisplayName &&
		s.WorkName == other.WorkName &&
		s.EnteredAt.Equal(other.EnteredAt) &&
		s.Until.Equal(other.Until) &&
		s.Appearance == other.Appearance &&
		s.MenuCode == other.MenuCode &&
		s.State == other.State &&
		s.CurrentStateStartedAt.Equal(other.CurrentStateStartedAt) &&
		s.CurrentStateUntil.Equal(other.CurrentStateUntil) &&
		s.CurrentSegmentStartedAt.Equal(other.CurrentSegmentStartedAt) &&
		s.CumulativeWorkSec == other.CumulativeWorkSec &&
		s.DailyCumulativeWorkSec == other.DailyCumulativeWorkSec &&
		s.UserProfileImageURL == other.UserProfileImageURL
}

func (s *SeatDoc) SetWorkName(name string) {
	s.WorkName = name
}

func (s *SeatDoc) ClearWorkName() {
	s.WorkName = ""
}

func (s *SeatDoc) SetMenuCode(code string) {
	s.MenuCode = code
}

func (s *SeatDoc) ClearMenuCode() {
	s.MenuCode = ""
}

func (s *SeatDoc) SetCurrentSegmentStartedAt(now time.Time) {
	s.CurrentSegmentStartedAt = now
}

// SetBreakDuration は休憩終了予定時刻（CurrentStateUntil）を変更する。
// WorkState では Until と CurrentStateUntil の同期（WorkDeadlineMatchesExit）を守るため
// このメソッドは BreakState のみ許可し、WorkState の変更は SetWorkDuration に限定する。
// BreakState でも Until を超える休憩終了予定時刻は BreakEndsBeforeExit 違反のため拒否する。
//
// 引数:
//   - newBreakUntil: 新しい休憩終了予定時刻
//
// 前提条件:
//   - s.State == BreakState
//   - newBreakUntil が s.CurrentStateStartedAt より前でないこと
//   - newBreakUntil が s.Until を超えないこと
//
// 戻り値:
//   - error: 前提条件を満たさない場合は非 nil。この場合 SeatDoc は変更しない。
//     正常に更新した場合は nil。
func (s *SeatDoc) SetBreakDuration(newBreakUntil time.Time) error {
	if s.State != BreakState {
		return fmt.Errorf("requires break state: seatID=%d userID=%s state=%s", s.SeatID, s.UserID, s.State)
	}
	if newBreakUntil.Before(s.CurrentStateStartedAt) {
		return fmt.Errorf("break end must not be before break start: seatID=%d userID=%s currentStateStartedAt=%s newBreakUntil=%s", s.SeatID, s.UserID, s.CurrentStateStartedAt, newBreakUntil)
	}
	if newBreakUntil.After(s.Until) {
		return fmt.Errorf("break end must not exceed auto-exit time: seatID=%d userID=%s until=%s newBreakUntil=%s", s.SeatID, s.UserID, s.Until, newBreakUntil)
	}

	s.CurrentStateUntil = newBreakUntil
	return nil
}

func (s *SeatDoc) RealtimeEntryDurationMin(now time.Time) time.Duration {
	return now.Sub(s.EnteredAt)
}

func (s *SeatDoc) RemainingWorkDuration(now time.Time) time.Duration {
	return s.Until.Sub(now)
}

// RemainingWorkMin は自動退室予定時刻までの残り時間（分）を返す。
// 負の値の場合は0を返す。
func (s *SeatDoc) RemainingWorkMin(now time.Time) int {
	return int(timeutil.NoNegativeDuration(s.Until.Sub(now)).Minutes())
}

// RemainingBreakMin は休憩終了予定時刻までの残り時間（分）を返す。
// 負の値の場合は0を返す。
func (s *SeatDoc) RemainingBreakMin(now time.Time) int {
	return int(timeutil.NoNegativeDuration(s.CurrentStateUntil.Sub(now)).Minutes())
}

// StartBreak は作業状態から休憩状態に遷移する。
// 現在の作業時間を累積し、日付跨ぎを考慮して当日の累積時間を計算する。
//
// 引数:
//   - now: 休憩開始時刻（JSTを想定）
//   - breakDurationMin: 休憩時間（分）
//
// 前提条件:
//   - s.State == WorkState
//
// 戻り値:
//   - error: 前提条件を満たさない場合は非 nil。正常に遷移した場合は nil。
func (s *SeatDoc) StartBreak(now time.Time, breakDurationMin int) error {
	if s.State != WorkState {
		return fmt.Errorf("requires work state: seatID=%d userID=%s state=%s", s.SeatID, s.UserID, s.State)
	}

	breakUntil := now.Add(time.Duration(breakDurationMin) * time.Minute)
	workedSec := int(timeutil.NoNegativeDuration(now.Sub(s.CurrentStateStartedAt)).Seconds())
	cumulativeWorkSec := s.CumulativeWorkSec + workedSec

	// 日付跨ぎを考慮して当日の累積時間を計算
	var dailyCumulativeWorkSec int
	if timeutil.IsBeforeJSTDayOf(s.CurrentStateStartedAt, now) {
		dailyCumulativeWorkSec = timeutil.SecondsOfDay(now)
	} else {
		dailyCumulativeWorkSec = s.DailyCumulativeWorkSec + workedSec
	}

	s.State = BreakState
	s.CurrentStateStartedAt = now
	s.CurrentStateUntil = breakUntil
	s.CurrentSegmentStartedAt = now
	s.CumulativeWorkSec = cumulativeWorkSec
	s.DailyCumulativeWorkSec = dailyCumulativeWorkSec

	// 休憩終了時刻がUntilを超えるときはUntilも延長する
	if breakUntil.After(s.Until) {
		s.Until = breakUntil
	}

	return nil
}

// ResumeWork は休憩状態から作業状態に復帰する。
// 日付跨ぎを考慮して当日の累積時間をリセットまたは維持する。
//
// 引数:
//   - now: 作業再開時刻（JSTを想定）
//   - workName: 設定する作業名（呼び出し側で引継ぎ判定を行う）
//
// 前提条件:
//   - s.State == BreakState
//
// 戻り値:
//   - error: 前提条件を満たさない場合は非 nil。正常に遷移した場合は nil。
func (s *SeatDoc) ResumeWork(now time.Time, workName string) error {
	if s.State != BreakState {
		return fmt.Errorf("requires break state: seatID=%d userID=%s state=%s", s.SeatID, s.UserID, s.State)
	}

	// 日付跨ぎを考慮して当日の累積時間を調整
	dailyCumulativeWorkSec := s.DailyCumulativeWorkSec
	if timeutil.IsBeforeJSTDayOf(s.CurrentStateStartedAt, now) {
		dailyCumulativeWorkSec = 0
	}

	s.State = WorkState
	s.CurrentStateStartedAt = now
	s.CurrentStateUntil = s.Until
	s.CurrentSegmentStartedAt = now
	s.DailyCumulativeWorkSec = dailyCumulativeWorkSec
	s.WorkName = workName

	return nil
}

// SetWorkDuration は作業時間（入室から退室まで）を変更する。
// Until と CurrentStateUntil を同時に更新する。
//
// 引数:
//   - newUntil: 新しい自動退室予定時刻
//
// 前提条件:
//   - s.State == WorkState
//
// 戻り値:
//   - error: 前提条件を満たさない場合は非 nil。更新に成功した場合は nil。
func (s *SeatDoc) SetWorkDuration(newUntil time.Time) error {
	if s.State != WorkState {
		return fmt.Errorf("requires work state: seatID=%d userID=%s state=%s", s.SeatID, s.UserID, s.State)
	}

	s.Until = newUntil
	s.CurrentStateUntil = newUntil
	return nil
}

// ExtendWorkDuration は作業時間を延長する。
// 最大作業時間を超えないように調整し、実際の延長時間を返す。
//
// 引数:
//   - now: 現在時刻（JSTを想定）
//   - requestedAddMin: 延長希望時間（分）
//   - maxWorkTimeMin: 最大作業時間（分、現在時刻からの上限）
//
// 戻り値:
//   - actualAddedMin: 実際に延長された時間（分）
//   - newRemainingMin: 延長後の残り時間（分）
//   - err: 前提条件を満たさない場合は非 nil（このとき actualAddedMin / newRemainingMin はゼロ値）
//
// 前提条件:
//   - s.State == WorkState
func (s *SeatDoc) ExtendWorkDuration(now time.Time, requestedAddMin int, maxWorkTimeMin int) (actualAddedMin int, newRemainingMin int, err error) {
	if s.State != WorkState {
		return 0, 0, fmt.Errorf("requires work state: seatID=%d userID=%s state=%s", s.SeatID, s.UserID, s.State)
	}

	newUntil := s.Until.Add(time.Duration(requestedAddMin) * time.Minute)
	remainingMin := int(timeutil.NoNegativeDuration(newUntil.Sub(now)).Minutes())

	// 最大作業時間を超えないように調整
	if remainingMin > maxWorkTimeMin {
		newUntil = now.Add(time.Duration(maxWorkTimeMin) * time.Minute)
	}

	actualAddedMin = int(timeutil.NoNegativeDuration(newUntil.Sub(s.Until)).Minutes())
	s.Until = newUntil
	s.CurrentStateUntil = newUntil
	newRemainingMin = int(timeutil.NoNegativeDuration(newUntil.Sub(now)).Minutes())

	return actualAddedMin, newRemainingMin, nil
}

// ExtendBreakDuration は休憩時間を延長する。
// 最大休憩時間を超えないように調整し、必要に応じてUntilも延長する。
// 休憩の終わりがすでに最大休憩時間より後なら（休憩中の !in の時間指定で起こる）、早めずにそのまま保つ。
//
// 引数:
//   - now: 現在時刻（JSTを想定）
//   - requestedAddMin: 延長希望時間（分）
//   - maxBreakDurationMin: 最大休憩時間（分、休憩開始からの上限）
//
// 戻り値:
//   - actualAddedMin: 実際に延長された時間（分）
//   - newRemainingBreakMin: 延長後の休憩残り時間（分）
//   - newRemainingUntilExitMin: 延長後の自動退室までの残り時間（分）
//   - err: 前提条件を満たさない場合は非 nil（このとき他の戻り値はゼロ値）
//
// 前提条件:
//   - s.State == BreakState
func (s *SeatDoc) ExtendBreakDuration(now time.Time, requestedAddMin int, maxBreakDurationMin int) (actualAddedMin int, newRemainingBreakMin int, newRemainingUntilExitMin int, err error) {
	if s.State != BreakState {
		return 0, 0, 0, fmt.Errorf("requires break state: seatID=%d userID=%s state=%s", s.SeatID, s.UserID, s.State)
	}

	newBreakUntil := s.CurrentStateUntil.Add(time.Duration(requestedAddMin) * time.Minute)
	newBreakDuration := timeutil.NoNegativeDuration(newBreakUntil.Sub(s.CurrentStateStartedAt))

	// 最大休憩時間を超えないように調整
	if int(newBreakDuration.Minutes()) > maxBreakDurationMin {
		newBreakUntil = s.CurrentStateStartedAt.Add(time.Duration(maxBreakDurationMin) * time.Minute)
		if newBreakUntil.Before(s.CurrentStateUntil) {
			newBreakUntil = s.CurrentStateUntil
		}
	}

	actualAddedMin = int(timeutil.NoNegativeDuration(newBreakUntil.Sub(s.CurrentStateUntil)).Minutes())
	s.CurrentStateUntil = newBreakUntil

	// 休憩終了時刻がUntilを超える場合はUntilも延長
	if newBreakUntil.After(s.Until) {
		s.Until = newBreakUntil
	}

	newRemainingBreakMin = int(timeutil.NoNegativeDuration(s.CurrentStateUntil.Sub(now)).Minutes())
	newRemainingUntilExitMin = int(timeutil.NoNegativeDuration(s.Until.Sub(now)).Minutes())

	return actualAddedMin, newRemainingBreakMin, newRemainingUntilExitMin, nil
}

func (s *SeatDoc) GenerateWorkSegment(now time.Time, isMemberSeat bool) (WorkSegmentDoc, error) {
	if s.CurrentSegmentStartedAt.IsZero() {
		return WorkSegmentDoc{}, fmt.Errorf("currentSegmentStartedAt is zero for seatID: %d, userID: %s, isMemberSeat: %v", s.SeatID, s.UserID, isMemberSeat)
	}

	return WorkSegmentDoc{
		UserID:       s.UserID,
		SeatID:       s.SeatID,
		IsMemberSeat: isMemberSeat,
		SessionID:    s.SessionID,
		WorkName:     s.WorkName,
		SegmentType:  s.State,
		StartedAt:    s.CurrentSegmentStartedAt,
		EndedAt:      now,
		DurationSec:  int(timeutil.NoNegativeDuration(now.Sub(s.CurrentSegmentStartedAt)).Seconds()),
	}, nil
}
