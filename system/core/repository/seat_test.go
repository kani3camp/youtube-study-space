package repository

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"app.modules/core/timeutil"
)

const testTimeLayout = "2006-01-02 15:04:05"

// テスト用のヘルパー関数
func mustParseTime(layout, value string) time.Time {
	t, err := time.ParseInLocation(layout, value, timeutil.JapanLocation())
	if err != nil {
		panic(err)
	}
	return t
}

func mustSeat(mutate func(doc *SeatDoc)) SeatDoc {
	seat := SeatDoc{
		State:                   WorkState,
		WorkName:                "作業",
		CurrentStateStartedAt:   mustParseTime(testTimeLayout, "2026-02-01 10:00:00"),
		CurrentSegmentStartedAt: mustParseTime(testTimeLayout, "2026-02-01 10:00:00"),
		CurrentStateUntil:       mustParseTime(testTimeLayout, "2026-02-01 18:00:00"),
		Until:                   mustParseTime(testTimeLayout, "2026-02-01 18:00:00"),
	}
	if mutate != nil {
		mutate(&seat)
	}
	return seat
}

func TestSeatDoc_StartBreak(t *testing.T) {
	t.Run("通常の休憩開始", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.Until = mustParseTime(testTimeLayout, "2026-02-01 18:00:00")
			s.CumulativeWorkSec = 3600 // 既に1時間分累積
			s.DailyCumulativeWorkSec = 3600
		})

		now := mustParseTime(testTimeLayout, "2026-02-01 11:00:00") // 1時間作業
		err := seat.StartBreak(now, 15)

		assert.NoError(t, err)
		assert.Equal(t, BreakState, seat.State)
		assert.Equal(t, now, seat.CurrentStateStartedAt)
		assert.Equal(t, now, seat.CurrentSegmentStartedAt)
		assert.Equal(t, mustParseTime(testTimeLayout, "2026-02-01 18:00:00"), seat.Until) // 変化なし
		assert.Equal(t, mustParseTime(testTimeLayout, "2026-02-01 11:15:00"), seat.CurrentStateUntil)
		assert.Equal(t, 3600+3600, seat.CumulativeWorkSec) // 1時間+1時間
		assert.Equal(t, 3600+3600, seat.DailyCumulativeWorkSec)
		assert.Equal(t, "作業", seat.WorkName)
	})

	t.Run("休憩終了予定時刻がUntilを超える場合はUntilも延長する", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.Until = mustParseTime(testTimeLayout, "2026-02-01 11:20:00")
			s.CurrentStateUntil = mustParseTime(testTimeLayout, "2026-02-01 11:20:00")
		})

		now := mustParseTime(testTimeLayout, "2026-02-01 11:15:00")
		err := seat.StartBreak(now, 15)

		assert.NoError(t, err)
		assert.Equal(t, mustParseTime(testTimeLayout, "2026-02-01 11:30:00"), seat.Until)
		assert.Equal(t, mustParseTime(testTimeLayout, "2026-02-01 11:30:00"), seat.CurrentStateUntil)
	})

	t.Run("日付跨ぎなし_当日中の作業後に休憩", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.CurrentStateStartedAt = mustParseTime(testTimeLayout, "2026-02-01 09:00:00")
			s.CurrentSegmentStartedAt = mustParseTime(testTimeLayout, "2026-02-01 09:00:00")
			s.CumulativeWorkSec = 0
			s.DailyCumulativeWorkSec = 0
		})

		now := mustParseTime(testTimeLayout, "2026-02-01 12:00:00") // 3時間作業
		err := seat.StartBreak(now, 60)

		assert.NoError(t, err)
		assert.Equal(t, 3*3600, seat.CumulativeWorkSec)
		assert.Equal(t, 3*3600, seat.DailyCumulativeWorkSec)
	})

	t.Run("日付跨ぎあり_作業時間が当日の秒数を超える", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.CurrentStateStartedAt = mustParseTime(testTimeLayout, "2026-02-01 22:00:00")
			s.Until = mustParseTime(testTimeLayout, "2026-02-02 10:00:00")
			s.CumulativeWorkSec = 0
			s.DailyCumulativeWorkSec = 0
		})

		// 翌日の午前1時に休憩開始（3時間作業）
		now := mustParseTime(testTimeLayout, "2026-02-02 01:00:00")
		err := seat.StartBreak(now, 10)

		assert.NoError(t, err)
		assert.Equal(t, 3*3600, seat.CumulativeWorkSec)      // CumulativeWorkSecは実際の作業時間
		assert.Equal(t, 1*3600, seat.DailyCumulativeWorkSec) // DailyCumulativeWorkSecは当日の秒数（1時間分 = 3600秒）
	})

	t.Run("0分作業後の休憩", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.CurrentStateStartedAt = mustParseTime(testTimeLayout, "2026-02-01 10:00:00")
			s.CumulativeWorkSec = 1800
			s.DailyCumulativeWorkSec = 1800
		})

		now := mustParseTime(testTimeLayout, "2026-02-01 10:00:00") // 同じ時刻
		err := seat.StartBreak(now, 5)

		assert.NoError(t, err)
		assert.Equal(t, 1800, seat.CumulativeWorkSec) // 変化なし
		assert.Equal(t, 1800, seat.DailyCumulativeWorkSec)
	})

	t.Run("WorkState以外はエラー", func(t *testing.T) {
		seat := SeatDoc{
			SeatID:                  5,
			UserID:                  "user-abnormal",
			State:                   BreakState,
			WorkName:                "作業",
			CurrentStateStartedAt:   mustParseTime(testTimeLayout, "2026-02-01 10:00:00"),
			CurrentStateUntil:       mustParseTime(testTimeLayout, "2026-02-01 10:30:00"),
			CurrentSegmentStartedAt: mustParseTime(testTimeLayout, "2026-02-01 10:00:00"),
			Until:                   mustParseTime(testTimeLayout, "2026-02-01 18:00:00"),
			CumulativeWorkSec:       1234,
			DailyCumulativeWorkSec:  567,
		}
		before := seat

		now := mustParseTime(testTimeLayout, "2026-02-01 10:00:00")
		err := seat.StartBreak(now, 15)

		assert.Error(t, err)
		assert.Equal(t, before, seat)
	})
}

// 日またぎは秒に切り捨てた値でなく時刻のまま判定する。
// 0時の直前1秒以内に始まり、操作時刻の小数部が開始時刻より小さい場合も前日分を持ち越さない。
func TestSeatDoc_DailyCumulativeWorkSecAtMidnightBoundary(t *testing.T) {
	midnight := time.Date(2026, 2, 2, 0, 0, 0, 0, timeutil.JapanLocation())
	tests := []struct {
		name            string
		startedAt       time.Time
		now             time.Time
		wantAfterBreak  int
		wantAfterResume int
	}{
		{name: "0時の直前1秒以内に開始", startedAt: midnight.Add(-100 * time.Millisecond), now: midnight.Add(time.Hour + 200*time.Millisecond), wantAfterBreak: 3600, wantAfterResume: 0},
		{name: "0時ちょうどに開始", startedAt: midnight, now: midnight.Add(time.Hour + 200*time.Millisecond), wantAfterBreak: 600 + 3600, wantAfterResume: 600},
		{name: "時計の逆行で開始が翌日", startedAt: midnight.Add(100 * time.Millisecond), now: midnight.Add(-100 * time.Millisecond), wantAfterBreak: 600, wantAfterResume: 600},
	}
	for _, tt := range tests {
		newSeat := func(state SeatState) SeatDoc {
			return mustSeat(func(s *SeatDoc) {
				s.State = state
				s.CurrentStateStartedAt = tt.startedAt
				s.CurrentSegmentStartedAt = tt.startedAt
				s.Until = midnight.Add(10 * time.Hour)
				s.CumulativeWorkSec = 600
				s.DailyCumulativeWorkSec = 600
			})
		}
		t.Run(tt.name+"_作業から休憩へ", func(t *testing.T) {
			seat := newSeat(WorkState)
			assert.NoError(t, seat.StartBreak(tt.now, 10))
			assert.Equal(t, tt.wantAfterBreak, seat.DailyCumulativeWorkSec)
		})
		t.Run(tt.name+"_休憩から作業へ", func(t *testing.T) {
			seat := newSeat(BreakState)
			assert.NoError(t, seat.ResumeWork(tt.now, "作業"))
			assert.Equal(t, tt.wantAfterResume, seat.DailyCumulativeWorkSec)
			assert.Equal(t, 600, seat.CumulativeWorkSec)
		})
	}
}

func TestSeatDoc_ResumeWork(t *testing.T) {
	t.Run("通常の作業再開_作業名変更", func(t *testing.T) {
		seat := SeatDoc{
			State:                  BreakState,
			CurrentStateStartedAt:  mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
			Until:                  mustParseTime(testTimeLayout, "2026-02-01 18:00:00"),
			WorkName:               "既存の作業",
			CumulativeWorkSec:      7200, // 2時間分
			DailyCumulativeWorkSec: 7200, // 2時間分
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 13:00:00") // 1時間休憩
		err := seat.ResumeWork(now, "新しい作業")

		assert.NoError(t, err)
		assert.Equal(t, WorkState, seat.State)
		assert.Equal(t, now, seat.CurrentStateStartedAt)
		assert.Equal(t, now, seat.CurrentSegmentStartedAt)
		assert.Equal(t, seat.Until, seat.CurrentStateUntil)
		assert.Equal(t, "新しい作業", seat.WorkName)
		assert.Equal(t, 7200, seat.CumulativeWorkSec)      // 変化なし
		assert.Equal(t, 7200, seat.DailyCumulativeWorkSec) // 変化なし
	})

	t.Run("WorkName引継ぎ_呼び出し側で既存の作業名を渡す", func(t *testing.T) {
		seat := SeatDoc{
			State:                  BreakState,
			CurrentStateStartedAt:  mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
			Until:                  mustParseTime(testTimeLayout, "2026-02-01 18:00:00"),
			WorkName:               "既存の作業名",
			DailyCumulativeWorkSec: 3600,
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 12:30:00")
		// 呼び出し側で既存の作業名を渡す
		err := seat.ResumeWork(now, seat.WorkName)

		assert.NoError(t, err)
		assert.Equal(t, "既存の作業名", seat.WorkName)
	})

	t.Run("WorkNameクリア_空文字列を明示的に設定", func(t *testing.T) {
		seat := SeatDoc{
			State:                  BreakState,
			CurrentStateStartedAt:  mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
			Until:                  mustParseTime(testTimeLayout, "2026-02-01 18:00:00"),
			WorkName:               "クリアする作業名",
			DailyCumulativeWorkSec: 3600,
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 12:30:00")
		err := seat.ResumeWork(now, "") // 空文字列で明示的にクリア

		assert.NoError(t, err)
		assert.Equal(t, "", seat.WorkName) // クリアされる
	})

	t.Run("日付跨ぎなし_当日中の休憩後に再開", func(t *testing.T) {
		seat := SeatDoc{
			State:                  BreakState,
			CurrentStateStartedAt:  mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
			Until:                  mustParseTime(testTimeLayout, "2026-02-01 18:00:00"),
			DailyCumulativeWorkSec: 10800, // 3時間分
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 13:00:00") // 1時間休憩
		err := seat.ResumeWork(now, "再開")

		assert.NoError(t, err)
		assert.Equal(t, 10800, seat.DailyCumulativeWorkSec) // 変化なし
	})

	t.Run("日付跨ぎあり_休憩時間が当日の秒数を超える", func(t *testing.T) {
		seat := SeatDoc{
			State:                   BreakState,
			CurrentStateStartedAt:   mustParseTime(testTimeLayout, "2026-02-01 22:00:00"),
			CurrentSegmentStartedAt: mustParseTime(testTimeLayout, "2026-02-01 22:00:00"),
			Until:                   mustParseTime(testTimeLayout, "2026-02-02 18:00:00"),
			CumulativeWorkSec:       3600, // 1時間分
			DailyCumulativeWorkSec:  3600, // 1時間分
		}

		// 翌日の午前2時に再開（4時間休憩）
		now := mustParseTime(testTimeLayout, "2026-02-02 02:00:00")
		err := seat.ResumeWork(now, "翌日再開")

		assert.NoError(t, err)
		assert.Equal(t, 3600, seat.CumulativeWorkSec)   // リセットされない
		assert.Equal(t, 0, seat.DailyCumulativeWorkSec) // リセットされる
	})

	t.Run("Untilの引継ぎ確認", func(t *testing.T) {
		until := mustParseTime(testTimeLayout, "2026-02-01 20:00:00")
		seat := SeatDoc{
			State:                  BreakState,
			CurrentStateStartedAt:  mustParseTime(testTimeLayout, "2026-02-01 15:00:00"),
			Until:                  until,
			DailyCumulativeWorkSec: 0,
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 15:30:00")
		err := seat.ResumeWork(now, "作業")

		assert.NoError(t, err)
		assert.Equal(t, until, seat.CurrentStateUntil)
	})

	t.Run("0分休憩後の再開", func(t *testing.T) {
		seat := SeatDoc{
			State:                  BreakState,
			CurrentStateStartedAt:  mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
			Until:                  mustParseTime(testTimeLayout, "2026-02-01 18:00:00"),
			DailyCumulativeWorkSec: 3600,
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 12:00:00") // 同じ時刻
		err := seat.ResumeWork(now, "即再開")

		assert.NoError(t, err)
		assert.Equal(t, 3600, seat.DailyCumulativeWorkSec) // 変化なし
	})

	t.Run("BreakState以外はエラー", func(t *testing.T) {
		seat := SeatDoc{
			SeatID:                  7,
			UserID:                  "user-resume-abnormal",
			State:                   WorkState,
			WorkName:                "一覧だけの作業名",
			CurrentStateStartedAt:   mustParseTime(testTimeLayout, "2026-02-01 11:00:00"),
			CurrentStateUntil:       mustParseTime(testTimeLayout, "2026-02-01 18:00:00"),
			CurrentSegmentStartedAt: mustParseTime(testTimeLayout, "2026-02-01 11:00:00"),
			Until:                   mustParseTime(testTimeLayout, "2026-02-01 18:00:00"),
			DailyCumulativeWorkSec:  999,
		}
		before := seat

		now := mustParseTime(testTimeLayout, "2026-02-01 12:00:00")
		err := seat.ResumeWork(now, "")

		assert.Error(t, err)
		assert.Equal(t, before, seat)
	})
}

func TestSeatDoc_SetWorkDuration(t *testing.T) {
	t.Run("通常の作業時間変更", func(t *testing.T) {
		seat := mustSeat(nil)

		newUntil := mustParseTime(testTimeLayout, "2026-02-01 20:00:00")
		err := seat.SetWorkDuration(newUntil)

		assert.NoError(t, err)
		assert.Equal(t, newUntil, seat.Until)
		assert.Equal(t, newUntil, seat.CurrentStateUntil)
	})

	t.Run("延長ケース", func(t *testing.T) {
		original := mustParseTime(testTimeLayout, "2026-02-01 17:00:00")
		seat := mustSeat(func(s *SeatDoc) {
			s.Until = original
			s.CurrentStateUntil = original
		})

		extended := mustParseTime(testTimeLayout, "2026-02-01 19:00:00")
		err := seat.SetWorkDuration(extended)

		assert.NoError(t, err)
		assert.Equal(t, extended, seat.Until)
		assert.Equal(t, extended, seat.CurrentStateUntil)
	})

	t.Run("短縮ケース", func(t *testing.T) {
		original := mustParseTime(testTimeLayout, "2026-02-01 19:00:00")
		seat := mustSeat(func(s *SeatDoc) {
			s.Until = original
			s.CurrentStateUntil = original
		})

		shortened := mustParseTime(testTimeLayout, "2026-02-01 17:00:00")
		err := seat.SetWorkDuration(shortened)

		assert.NoError(t, err)
		assert.Equal(t, shortened, seat.Until)
		assert.Equal(t, shortened, seat.CurrentStateUntil)
	})

	t.Run("UntilとCurrentStateUntilの同期確認", func(t *testing.T) {
		seat := mustSeat(nil)

		newUntil := mustParseTime(testTimeLayout, "2026-02-01 21:00:00")
		err := seat.SetWorkDuration(newUntil)

		assert.NoError(t, err)
		assert.Equal(t, seat.Until, seat.CurrentStateUntil)
	})

	t.Run("WorkState以外はエラー", func(t *testing.T) {
		until := mustParseTime(testTimeLayout, "2026-02-01 18:00:00")
		breakUntil := mustParseTime(testTimeLayout, "2026-02-01 13:00:00")
		seat := SeatDoc{
			SeatID:                11,
			UserID:                "user-setduration-abnormal",
			State:                 BreakState,
			Until:                 until,
			CurrentStateUntil:     breakUntil,
			CurrentStateStartedAt: mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
		}
		before := seat

		err := seat.SetWorkDuration(mustParseTime(testTimeLayout, "2026-02-01 21:00:00"))

		assert.Error(t, err)
		assert.Equal(t, before, seat)
	})
}

func TestSeatDoc_SetBreakDuration(t *testing.T) {
	breakStart := mustParseTime(testTimeLayout, "2026-02-01 12:00:00")
	breakUntil := mustParseTime(testTimeLayout, "2026-02-01 12:30:00")
	until := mustParseTime(testTimeLayout, "2026-02-01 18:00:00")

	newBreakSeat := func() SeatDoc {
		return SeatDoc{
			State:                 BreakState,
			CurrentStateStartedAt: breakStart,
			CurrentStateUntil:     breakUntil,
			Until:                 until,
		}
	}

	t.Run("通常の休憩時間変更_BreakEndsBeforeExitは保持", func(t *testing.T) {
		seat := newBreakSeat()

		newBreakUntil := mustParseTime(testTimeLayout, "2026-02-01 13:30:00")
		err := seat.SetBreakDuration(newBreakUntil)

		assert.NoError(t, err)
		assert.Equal(t, newBreakUntil, seat.CurrentStateUntil)
		assert.Equal(t, until, seat.Until) // 自動退室時刻は変わらない
	})

	t.Run("短縮ケース", func(t *testing.T) {
		seat := newBreakSeat()

		shortened := mustParseTime(testTimeLayout, "2026-02-01 12:10:00")
		err := seat.SetBreakDuration(shortened)

		assert.NoError(t, err)
		assert.Equal(t, shortened, seat.CurrentStateUntil)
		assert.Equal(t, until, seat.Until)
	})

	t.Run("Untilちょうどの休憩終了は許可", func(t *testing.T) {
		seat := newBreakSeat()

		err := seat.SetBreakDuration(until)

		assert.NoError(t, err)
		assert.Equal(t, until, seat.CurrentStateUntil)
		assert.Equal(t, until, seat.Until)
	})

	t.Run("WorkStateでは拒否", func(t *testing.T) {
		workUntil := mustParseTime(testTimeLayout, "2026-02-01 18:00:00")
		seat := SeatDoc{
			State:                 WorkState,
			CurrentStateStartedAt: mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
			CurrentStateUntil:     workUntil,
			Until:                 workUntil,
		}
		before := seat

		err := seat.SetBreakDuration(mustParseTime(testTimeLayout, "2026-02-01 13:30:00"))

		assert.Error(t, err)
		assert.Equal(t, before, seat) // WorkDeadlineMatchesExit を破る変更は適用されない
	})

	t.Run("BreakStateでUntilを超える値は拒否", func(t *testing.T) {
		seat := newBreakSeat()
		before := seat

		err := seat.SetBreakDuration(mustParseTime(testTimeLayout, "2026-02-01 18:30:00"))

		assert.Error(t, err)
		assert.Equal(t, before, seat) // BreakEndsBeforeExit を破る変更は適用されない
	})

	t.Run("休憩開始時刻より前の値は拒否", func(t *testing.T) {
		seat := newBreakSeat()
		before := seat

		err := seat.SetBreakDuration(mustParseTime(testTimeLayout, "2026-02-01 11:00:00"))

		assert.Error(t, err)
		assert.Equal(t, before, seat)
	})

	t.Run("ゼロ値は拒否", func(t *testing.T) {
		seat := newBreakSeat()
		before := seat

		err := seat.SetBreakDuration(time.Time{})

		assert.Error(t, err)
		assert.Equal(t, before, seat)
	})
}

func TestSeatDoc_ExtendWorkDuration(t *testing.T) {
	time1600 := mustParseTime(testTimeLayout, "2026-02-01 16:00:00")
	time1700 := mustParseTime(testTimeLayout, "2026-02-01 17:00:00")
	time1800 := mustParseTime(testTimeLayout, "2026-02-01 18:00:00")

	t.Run("通常の延長", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.Until = time1700
			s.CurrentStateUntil = time1700
		})

		now := time1600
		actualAdded, newRemaining, err := seat.ExtendWorkDuration(now, 60, 180) // 60分延長、最大180分

		assert.NoError(t, err)
		assert.Equal(t, 60, actualAdded)
		assert.Equal(t, 120, newRemaining) // 元々60分残り + 60分延長 = 120分
		assert.Equal(t, time1800, seat.Until)
		assert.Equal(t, time1800, seat.CurrentStateUntil)
	})

	t.Run("最大値超過_maxWorkTimeMinで制限", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.Until = time1700
			s.CurrentStateUntil = time1700
		})

		now := time1600
		actualAdded, newRemaining, err := seat.ExtendWorkDuration(now, 200, 120) // 200分延長希望、最大120分

		assert.NoError(t, err)
		// 最大120分までしか延長できない（現在から120分後 = 18:00）
		// 元のUntilは17:00だったので、実際の延長は60分
		assert.Equal(t, 60, actualAdded)
		assert.Equal(t, 120, newRemaining)
		assert.Equal(t, time1800, seat.Until)
	})

	t.Run("最大値ギリギリ", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.Until = time1700
			s.CurrentStateUntil = time1700
		})

		now := time1600
		actualAdded, newRemaining, err := seat.ExtendWorkDuration(now, 120, 120) // 120分延長、最大120分

		assert.NoError(t, err)
		assert.Equal(t, 60, actualAdded) // 17:00まで60分残っているので、追加は60分
		assert.Equal(t, 120, newRemaining)
		assert.Equal(t, time1800, seat.Until)
	})

	t.Run("延長なし_0分", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.Until = time1700
			s.CurrentStateUntil = time1700
		})

		now := time1600
		actualAdded, newRemaining, err := seat.ExtendWorkDuration(now, 0, 180)

		assert.NoError(t, err)
		assert.Equal(t, 0, actualAdded)
		assert.Equal(t, 60, newRemaining) // 元々60分残り
		assert.Equal(t, time1700, seat.Until)
	})

	t.Run("現在時刻=Until", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.Until = time1600
			s.CurrentStateUntil = time1600
		})

		now := time1600 // ちょうどUntilの時間
		actualAdded, newRemaining, err := seat.ExtendWorkDuration(now, 60, 180)

		assert.NoError(t, err)
		assert.Equal(t, 60, actualAdded)
		assert.Equal(t, 60, newRemaining)
		assert.Equal(t, time1700, seat.Until)
	})

	t.Run("現在時刻がUntilを過ぎている場合", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.Until = time1600
			s.CurrentStateUntil = time1600
		})

		now := time1700 // 既に過ぎている
		actualAdded, newRemaining, err := seat.ExtendWorkDuration(now, 60, 180)

		assert.NoError(t, err)
		// 60分延長されるので17:00になる
		assert.Equal(t, 60, actualAdded) // 16:00 → 17:00なので60分
		assert.Equal(t, 0, newRemaining) // 17:00 → 17:00なので0分
		assert.Equal(t, time1700, seat.Until)
	})

	t.Run("UntilとCurrentStateUntilの同期確認", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.Until = time1700
			s.CurrentStateUntil = time1700
		})

		now := time1600
		_, _, err := seat.ExtendWorkDuration(now, 30, 180)

		assert.NoError(t, err)
		assert.Equal(t, seat.Until, seat.CurrentStateUntil)
	})

	t.Run("WorkState以外はエラー", func(t *testing.T) {
		time1700 := mustParseTime(testTimeLayout, "2026-02-01 17:00:00")
		seat := SeatDoc{
			SeatID:                13,
			UserID:                "user-extendwork-abnormal",
			State:                 BreakState,
			Until:                 time1700,
			CurrentStateUntil:     time1700,
			CurrentStateStartedAt: mustParseTime(testTimeLayout, "2026-02-01 16:00:00"),
			CumulativeWorkSec:     42,
		}
		before := seat

		now := mustParseTime(testTimeLayout, "2026-02-01 16:00:00")
		_, _, err := seat.ExtendWorkDuration(now, 60, 180)

		assert.Error(t, err)
		assert.Equal(t, before, seat)
	})
}

func TestSeatDoc_RemainingWorkMin(t *testing.T) {
	t.Run("正の残り時間", func(t *testing.T) {
		seat := mustSeat(nil)

		now := mustParseTime(testTimeLayout, "2026-02-01 17:00:00")
		remaining := seat.RemainingWorkMin(now)

		assert.Equal(t, 60, remaining)
	})

	t.Run("負の残り時間は0", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.Until = mustParseTime(testTimeLayout, "2026-02-01 17:00:00")
		})

		now := mustParseTime(testTimeLayout, "2026-02-01 18:00:00") // 既に過ぎている
		remaining := seat.RemainingWorkMin(now)

		assert.Equal(t, 0, remaining)
	})

	t.Run("0分残り", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.Until = mustParseTime(testTimeLayout, "2026-02-01 17:00:00")
		})

		now := mustParseTime(testTimeLayout, "2026-02-01 17:00:00")
		remaining := seat.RemainingWorkMin(now)

		assert.Equal(t, 0, remaining)
	})

	t.Run("数秒残りは切り捨て", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.Until = mustParseTime(testTimeLayout, "2026-02-01 17:00:30")
		})

		now := mustParseTime(testTimeLayout, "2026-02-01 17:00:00")
		remaining := seat.RemainingWorkMin(now)

		assert.Equal(t, 0, remaining) // 30秒は0分
	})
}

func TestSeatDoc_RemainingBreakMin(t *testing.T) {
	t.Run("正の残り時間", func(t *testing.T) {
		seat := SeatDoc{
			CurrentStateUntil: mustParseTime(testTimeLayout, "2026-02-01 13:00:00"),
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 12:30:00")
		remaining := seat.RemainingBreakMin(now)

		assert.Equal(t, 30, remaining)
	})

	t.Run("負の残り時間は0", func(t *testing.T) {
		seat := SeatDoc{
			CurrentStateUntil: mustParseTime(testTimeLayout, "2026-02-01 13:00:00"),
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 14:00:00") // 既に過ぎている
		remaining := seat.RemainingBreakMin(now)

		assert.Equal(t, 0, remaining)
	})

	t.Run("0分残り", func(t *testing.T) {
		seat := SeatDoc{
			CurrentStateUntil: mustParseTime(testTimeLayout, "2026-02-01 13:00:00"),
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 13:00:00")
		remaining := seat.RemainingBreakMin(now)

		assert.Equal(t, 0, remaining)
	})

	t.Run("数秒残りは切り捨て", func(t *testing.T) {
		seat := mustSeat(func(s *SeatDoc) {
			s.CurrentStateUntil = mustParseTime(testTimeLayout, "2026-02-01 13:00:30")
		})

		now := mustParseTime(testTimeLayout, "2026-02-01 13:00:00")
		remaining := seat.RemainingBreakMin(now)

		assert.Equal(t, 0, remaining)
	})
}

func TestSeatDoc_ExtendBreakDuration(t *testing.T) {
	time1300 := mustParseTime(testTimeLayout, "2026-02-01 13:00:00")
	time1800 := mustParseTime(testTimeLayout, "2026-02-01 18:00:00")
	time1830 := mustParseTime(testTimeLayout, "2026-02-01 18:30:00")

	t.Run("通常の延長_Untilは延長なし", func(t *testing.T) {
		seat := SeatDoc{
			State:                 BreakState,
			CurrentStateStartedAt: mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
			CurrentStateUntil:     mustParseTime(testTimeLayout, "2026-02-01 13:00:00"),
			Until:                 time1800,
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 12:30:00")
		actualAdded, remainingBreak, remainingExit, err := seat.ExtendBreakDuration(now, 30, 120)

		assert.NoError(t, err)
		assert.Equal(t, 30, actualAdded)
		assert.Equal(t, 60, remainingBreak) // 12:30 → 13:30 = 60分
		assert.Equal(t, 330, remainingExit) // 12:30 → 18:00 = 330分
		assert.Equal(t, mustParseTime(testTimeLayout, "2026-02-01 13:30:00"), seat.CurrentStateUntil)
		assert.Equal(t, time1800, seat.Until) // 変化なし
	})

	t.Run("Untilも延長_休憩終了時刻がUntilを超える", func(t *testing.T) {
		seat := SeatDoc{
			State:                 BreakState,
			CurrentStateStartedAt: mustParseTime(testTimeLayout, "2026-02-01 17:00:00"),
			CurrentStateUntil:     mustParseTime(testTimeLayout, "2026-02-01 17:30:00"),
			Until:                 time1800,
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 17:15:00")
		actualAdded, remainingBreak, remainingExit, err := seat.ExtendBreakDuration(now, 60, 120)

		assert.NoError(t, err)
		// 休憩が18:30まで延長される（Untilの18:00を超える）
		assert.Equal(t, 60, actualAdded)
		assert.Equal(t, 75, remainingBreak) // 17:15 → 18:30 = 75分
		assert.Equal(t, 75, remainingExit)  // Untilも18:30に延長される
		assert.Equal(t, time1830, seat.CurrentStateUntil)
		assert.Equal(t, time1830, seat.Until)
	})

	t.Run("最大値超過_maxBreakDurationMinで制限", func(t *testing.T) {
		seat := SeatDoc{
			State:                 BreakState,
			CurrentStateStartedAt: mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
			CurrentStateUntil:     mustParseTime(testTimeLayout, "2026-02-01 12:30:00"),
			Until:                 time1800,
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 12:15:00")
		actualAdded, remainingBreak, remainingExit, err := seat.ExtendBreakDuration(now, 200, 60) // 200分延長希望、最大60分

		assert.NoError(t, err)
		// 休憩開始から最大60分（13:00まで）
		assert.Equal(t, 30, actualAdded)    // 12:30 → 13:00 = 30分
		assert.Equal(t, 45, remainingBreak) // 12:15 → 13:00 = 45分
		assert.Equal(t, 345, remainingExit) // 12:15 → 18:00 = 345分
		assert.Equal(t, time1300, seat.CurrentStateUntil)
		assert.Equal(t, time1800, seat.Until)
	})

	t.Run("今の終わりが最大値より後なら短くしない", func(t *testing.T) {
		seat := SeatDoc{
			State:                 BreakState,
			CurrentStateStartedAt: mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
			CurrentStateUntil:     time1300,
			Until:                 time1800,
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 12:15:00")
		actualAdded, remainingBreak, remainingExit, err := seat.ExtendBreakDuration(now, 10, 30) // 最大値は12:30まで

		assert.NoError(t, err)
		assert.Equal(t, 0, actualAdded)
		assert.Equal(t, 45, remainingBreak) // 12:15 → 13:00 = 45分
		assert.Equal(t, 345, remainingExit) // 12:15 → 18:00 = 345分
		assert.Equal(t, time1300, seat.CurrentStateUntil)
		assert.Equal(t, time1800, seat.Until)
	})

	t.Run("秒の端数があっても最大値を1秒も超えない", func(t *testing.T) {
		seat := SeatDoc{
			State:                 BreakState,
			CurrentStateStartedAt: mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
			CurrentStateUntil:     mustParseTime(testTimeLayout, "2026-02-01 12:59:30"),
			Until:                 mustParseTime(testTimeLayout, "2026-02-01 12:59:30"),
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 12:00:30")
		actualAdded, remainingBreak, remainingExit, err := seat.ExtendBreakDuration(now, 1, 60) // 最大値は13:00:00まで

		assert.NoError(t, err)
		assert.Equal(t, 0, actualAdded) // 30秒
		assert.Equal(t, 59, remainingBreak)
		assert.Equal(t, 59, remainingExit)
		assert.Equal(t, time1300, seat.CurrentStateUntil)
		assert.Equal(t, time1300, seat.Until)
	})

	t.Run("延長なし_0分", func(t *testing.T) {
		originalBreakUntil := time1300
		originalUntil := time1800
		seat := SeatDoc{
			State:                 BreakState,
			CurrentStateStartedAt: mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
			CurrentStateUntil:     originalBreakUntil,
			Until:                 originalUntil,
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 12:30:00")
		actualAdded, remainingBreak, remainingExit, err := seat.ExtendBreakDuration(now, 0, 120)

		assert.NoError(t, err)
		assert.Equal(t, 0, actualAdded)
		assert.Equal(t, 30, remainingBreak) // 12:30 → 13:00 = 30分
		assert.Equal(t, 330, remainingExit) // 12:30 → 18:00 = 330分
		assert.Equal(t, originalBreakUntil, seat.CurrentStateUntil)
		assert.Equal(t, originalUntil, seat.Until)
	})

	t.Run("最大休憩時間ギリギリ", func(t *testing.T) {
		seat := SeatDoc{
			State:                 BreakState,
			CurrentStateStartedAt: mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
			CurrentStateUntil:     mustParseTime(testTimeLayout, "2026-02-01 12:30:00"),
			Until:                 time1800,
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 12:15:00")
		actualAdded, _, _, err := seat.ExtendBreakDuration(now, 30, 60) // 開始から60分ちょうど

		assert.NoError(t, err)
		assert.Equal(t, 30, actualAdded)
		assert.Equal(t, mustParseTime(testTimeLayout, "2026-02-01 13:00:00"), seat.CurrentStateUntil)
	})

	t.Run("Untilとの関係_休憩がUntilギリギリまで", func(t *testing.T) {
		seat := SeatDoc{
			State:                 BreakState,
			CurrentStateStartedAt: mustParseTime(testTimeLayout, "2026-02-01 17:00:00"),
			CurrentStateUntil:     mustParseTime(testTimeLayout, "2026-02-01 17:30:00"),
			Until:                 time1800,
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 17:15:00")
		_, remainingBreak, remainingExit, err := seat.ExtendBreakDuration(now, 30, 120)

		assert.NoError(t, err)
		// 休憩は18:00まで（Untilと同じ）
		assert.Equal(t, 45, remainingBreak) // 17:15 → 18:00
		assert.Equal(t, 45, remainingExit)
		assert.Equal(t, time1800, seat.CurrentStateUntil)
		assert.Equal(t, time1800, seat.Until)
	})

	t.Run("現在時刻=CurrentStateUntil", func(t *testing.T) {
		seat := SeatDoc{
			State:                 BreakState,
			CurrentStateStartedAt: mustParseTime(testTimeLayout, "2026-02-01 17:00:00"),
			CurrentStateUntil:     mustParseTime(testTimeLayout, "2026-02-01 17:30:00"),
			Until:                 time1800,
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 17:30:00")
		_, remainingBreak, remainingExit, err := seat.ExtendBreakDuration(now, 30, 120)

		assert.NoError(t, err)
		assert.Equal(t, 30, remainingBreak)
		assert.Equal(t, 30, remainingExit)
		assert.Equal(t, time1800, seat.CurrentStateUntil)
		assert.Equal(t, time1800, seat.Until)
	})

	t.Run("複雑なケース_最大値制限とUntil延長の両方", func(t *testing.T) {
		seat := SeatDoc{
			State:                 BreakState,
			CurrentStateStartedAt: mustParseTime(testTimeLayout, "2026-02-01 17:30:00"),
			CurrentStateUntil:     mustParseTime(testTimeLayout, "2026-02-01 17:45:00"),
			Until:                 time1800,
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 17:40:00")
		actualAdded, remainingBreak, remainingExit, err := seat.ExtendBreakDuration(now, 100, 60) // 100分希望、最大60分

		assert.NoError(t, err)
		// 開始から60分 = 18:30
		assert.Equal(t, 45, actualAdded)    // 17:45 → 18:30 = 45分
		assert.Equal(t, 50, remainingBreak) // 17:40 → 18:30 = 50分
		assert.Equal(t, 50, remainingExit)  // Untilも18:30
		assert.Equal(t, time1830, seat.CurrentStateUntil)
		assert.Equal(t, time1830, seat.Until)
	})

	t.Run("BreakState以外はエラー", func(t *testing.T) {
		time1800 := mustParseTime(testTimeLayout, "2026-02-01 18:00:00")
		time1300 := mustParseTime(testTimeLayout, "2026-02-01 13:00:00")
		time1200 := mustParseTime(testTimeLayout, "2026-02-01 12:00:00")
		seat := SeatDoc{
			SeatID:                 17,
			UserID:                 "user-extendbreak-abnormal",
			State:                  WorkState,
			Until:                  time1800,
			CurrentStateUntil:      time1300,
			CurrentStateStartedAt:  time1200,
			DailyCumulativeWorkSec: 777,
		}
		before := seat

		now := mustParseTime(testTimeLayout, "2026-02-01 12:30:00")
		_, _, _, err := seat.ExtendBreakDuration(now, 30, 120)

		assert.Error(t, err)
		assert.Equal(t, before, seat)
	})
}

func TestSeatDoc_GenerateWorkSegment(t *testing.T) {
	t.Run("通常の作業セグメントを生成できること", func(t *testing.T) {
		seat := SeatDoc{
			UserID:                  "user-1",
			SeatID:                  1,
			SessionID:               "session-1",
			State:                   WorkState,
			WorkName:                "数学",
			CurrentSegmentStartedAt: mustParseTime(testTimeLayout, "2026-02-01 09:15:00"),
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 10:45:30")
		workSegment, err := seat.GenerateWorkSegment(now, true)

		assert.NoError(t, err)
		assert.Equal(t, WorkSegmentDoc{
			UserID:       "user-1",
			SeatID:       1,
			IsMemberSeat: true,
			SessionID:    "session-1",
			WorkName:     "数学",
			SegmentType:  WorkState,
			StartedAt:    mustParseTime(testTimeLayout, "2026-02-01 09:15:00"),
			EndedAt:      now,
			DurationSec:  5430,
		}, workSegment)
	})

	t.Run("休憩セグメントでも通常のWorkNameを返すこと", func(t *testing.T) {
		seat := SeatDoc{
			UserID:                  "user-2",
			SeatID:                  2,
			SessionID:               "session-2",
			State:                   BreakState,
			WorkName:                "英語",
			CurrentSegmentStartedAt: mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 12:10:00")
		workSegment, err := seat.GenerateWorkSegment(now, false)

		assert.NoError(t, err)
		assert.Equal(t, WorkSegmentDoc{
			UserID:       "user-2",
			SeatID:       2,
			IsMemberSeat: false,
			SessionID:    "session-2",
			WorkName:     "英語",
			SegmentType:  BreakState,
			StartedAt:    mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
			EndedAt:      now,
			DurationSec:  600,
		}, workSegment)
	})

	t.Run("CurrentSegmentStartedAt = now なら DurationSec = 0", func(t *testing.T) {
		seat := SeatDoc{
			UserID:                  "user-3",
			SeatID:                  3,
			SessionID:               "session-3",
			State:                   WorkState,
			CurrentSegmentStartedAt: mustParseTime(testTimeLayout, "2026-02-01 12:00:00"),
		}
		now := mustParseTime(testTimeLayout, "2026-02-01 12:00:00")
		workSegment, err := seat.GenerateWorkSegment(now, false)

		assert.NoError(t, err)
		assert.Equal(t, WorkSegmentDoc{
			UserID:       "user-3",
			SeatID:       3,
			IsMemberSeat: false,
			SessionID:    "session-3",
			WorkName:     "",
			SegmentType:  WorkState, // StateがWorkStateのまま
			StartedAt:    now,
			EndedAt:      now,
			DurationSec:  0,
		}, workSegment)
	})

	t.Run("CurrentSegmentStartedAtがゼロ値だった場合にエラーを返すこと", func(t *testing.T) {
		seat := SeatDoc{
			State: WorkState,
		}

		now := mustParseTime(testTimeLayout, "2026-02-01 12:00:00")
		workSegment, err := seat.GenerateWorkSegment(now, false)

		assert.Error(t, err)
		assert.Zero(t, workSegment)
	})
}

func TestSeatDoc_EqualComparesInstantsNotLocations(t *testing.T) {
	seat := mustSeat(nil)
	sameInstants := seat
	sameInstants.EnteredAt = seat.EnteredAt.UTC()
	sameInstants.Until = seat.Until.UTC()
	sameInstants.CurrentStateStartedAt = seat.CurrentStateStartedAt.UTC()
	sameInstants.CurrentStateUntil = seat.CurrentStateUntil.UTC()
	sameInstants.CurrentSegmentStartedAt = seat.CurrentSegmentStartedAt.UTC()

	assert.True(t, seat.Equal(sameInstants), "同じ時刻をタイムゾーン違いで表しただけなら同じ座席とみなす")
}

// SeatDoc のどのフィールドが変わっても Equal は false を返す。フィールド追加時に比較漏れがあれば失敗する。
func TestSeatDoc_EqualDetectsChangeInEveryField(t *testing.T) {
	base := SeatDoc{}
	baseValue := reflect.ValueOf(base)
	for i := range baseValue.NumField() {
		field := baseValue.Type().Field(i)
		t.Run(field.Name, func(t *testing.T) {
			changed := base
			reflect.ValueOf(&changed).Elem().Field(i).Set(nonZeroValue(t, field.Type))
			assert.False(t, base.Equal(changed), "%s の変更を検出できない", field.Name)
		})
	}
}

func nonZeroValue(t *testing.T, typ reflect.Type) reflect.Value {
	t.Helper()
	if typ == reflect.TypeFor[time.Time]() {
		return reflect.ValueOf(time.Date(2026, 1, 1, 0, 0, 0, 0, timeutil.JapanLocation()))
	}
	value := reflect.New(typ).Elem()
	switch typ.Kind() {
	case reflect.String:
		value.SetString("changed")
	case reflect.Int, reflect.Int64:
		value.SetInt(1)
	case reflect.Bool:
		value.SetBool(true)
	case reflect.Float32, reflect.Float64:
		value.SetFloat(1)
	case reflect.Struct:
		for i := range typ.NumField() {
			value.Field(i).Set(nonZeroValue(t, typ.Field(i).Type))
		}
	default:
		t.Fatalf("unsupported field kind %s: extend nonZeroValue and SeatDoc.Equal", typ.Kind())
	}
	return value
}
