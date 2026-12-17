package utils

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"app.modules/core/timeutil"
)

type InputCalcRankPoint struct {
	NetStudyDuration         time.Duration
	IsWorkNameSet            bool
	YesterdayContinuedActive bool
	CurrentStateStarted      time.Time
	LastActiveAt             time.Time
	PreviousRankPoint        int
}

type TestCaseRP struct {
	Name   string
	Input  InputCalcRankPoint
	Output int
}

func TestCalcNewRPExitRoom(t *testing.T) {
	testCases := []TestCaseRP{
		{
			Name: "基本的なケース（作業名なし）",
			Input: InputCalcRankPoint{
				NetStudyDuration:         57 * time.Minute,
				IsWorkNameSet:            false,
				YesterdayContinuedActive: false,
				CurrentStateStarted:      timeutil.JstNow().Add(-time.Hour),
				LastActiveAt:             timeutil.JstNow(),
				PreviousRankPoint:        0,
			},
			Output: 57,
		},
		{
			Name: "作業名あり",
			Input: InputCalcRankPoint{
				NetStudyDuration:         57 * time.Minute,
				IsWorkNameSet:            true,
				YesterdayContinuedActive: false,
				CurrentStateStarted:      timeutil.JstNow().Add(-time.Hour),
				LastActiveAt:             timeutil.JstNow(),
				PreviousRankPoint:        0,
			},
			Output: 62,
		},
		{
			Name: "連続アクティブ日あり",
			Input: InputCalcRankPoint{
				NetStudyDuration:         57 * time.Minute,
				IsWorkNameSet:            false,
				YesterdayContinuedActive: true,
				CurrentStateStarted:      timeutil.JstNow().Add(-time.Hour * 24 * 31),
				LastActiveAt:             timeutil.JstNow(),
				PreviousRankPoint:        0,
			},
			Output: 74, // 57 * (1 + 0.31)
		},
		{
			Name: "短時間",
			Input: InputCalcRankPoint{
				NetStudyDuration:         40 * time.Minute,
				IsWorkNameSet:            false,
				YesterdayContinuedActive: false,
				CurrentStateStarted:      timeutil.JstNow().Add(-time.Minute * 40),
				LastActiveAt:             timeutil.JstNow(),
				PreviousRankPoint:        0,
			},
			Output: 40,
		},
		{
			Name: "高いランクポイント（倍率減少）",
			Input: InputCalcRankPoint{
				NetStudyDuration:         100 * time.Minute,
				IsWorkNameSet:            false,
				YesterdayContinuedActive: false,
				CurrentStateStarted:      timeutil.JstNow().Add(-time.Hour * 2),
				LastActiveAt:             timeutil.JstNow(),
				PreviousRankPoint:        50000,
			},
			Output: 50070, // 100 * 0.7 + 50000
		},
		{
			Name: "高いランクポイント（最低倍率）",
			Input: InputCalcRankPoint{
				NetStudyDuration:         100 * time.Minute,
				IsWorkNameSet:            false,
				YesterdayContinuedActive: false,
				CurrentStateStarted:      timeutil.JstNow().Add(-time.Hour * 2),
				LastActiveAt:             timeutil.JstNow(),
				PreviousRankPoint:        90000,
			},
			Output: 90030, // 100 * 0.3 + 90000
		},
		{
			Name: "作業名と連続アクティブ（複合倍率）",
			Input: InputCalcRankPoint{
				NetStudyDuration:         100 * time.Minute,
				IsWorkNameSet:            true,
				YesterdayContinuedActive: true,
				CurrentStateStarted:      timeutil.JstNow().Add(-time.Hour * 24 * 2),
				LastActiveAt:             timeutil.JstNow(),
				PreviousRankPoint:        0,
			},
			Output: 112, // 100 * 1.1 * (1 + 0.02) = 112.2
		},
		{
			Name: "上限値を超えない",
			Input: InputCalcRankPoint{
				NetStudyDuration:         57 * time.Minute,
				IsWorkNameSet:            false,
				YesterdayContinuedActive: false,
				CurrentStateStarted:      timeutil.JstNow().Add(-time.Hour),
				LastActiveAt:             timeutil.JstNow(),
				PreviousRankPoint:        99990,
			},
			Output: 99999, // 99,990 + 57 * 0.3 = 99,990 + 17 = 100,007 > 99,999
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.Name, func(t *testing.T) {
			in := testCase.Input
			rp, err := CalcNewRPExitRoom(in.NetStudyDuration, in.IsWorkNameSet, in.YesterdayContinuedActive, in.CurrentStateStarted, in.LastActiveAt, in.PreviousRankPoint)
			assert.NoError(t, err)
			assert.Equal(t, testCase.Output, rp, "input: %+v", in)
		})
	}
}

type InputDailyUpdateRankPoint struct {
	LastPenaltyImposedDays      int
	IsContinuousActive          bool
	CurrentActivityStateStarted time.Time
	RankPoint                   int
	LastEntered                 time.Time
	LastExited                  time.Time
	JstNow                      time.Time
}

type OutputDailyUpdateRankPoint struct {
	LastPenaltyImposedDays      int
	IsContinuousActive          bool
	CurrentActivityStateStarted time.Time
	RankPoint                   int
}

type TestCaseDailyUpdateRankPoint struct {
	Name   string
	Input  InputDailyUpdateRankPoint
	Output OutputDailyUpdateRankPoint
}

func TestDailyUpdateRankPoint(t *testing.T) {
	jstNow := timeutil.JstNow()
	testCases := []TestCaseDailyUpdateRankPoint{
		{
			Name: "だいぶ前に登録だけした人",
			Input: InputDailyUpdateRankPoint{
				LastPenaltyImposedDays:      30,
				IsContinuousActive:          false,
				CurrentActivityStateStarted: time.Time{},
				RankPoint:                   0,
				LastEntered:                 time.Time{},
				LastExited:                  time.Time{},
				JstNow:                      jstNow,
			},
			Output: OutputDailyUpdateRankPoint{
				LastPenaltyImposedDays:      30,
				IsContinuousActive:          false,
				CurrentActivityStateStarted: time.Time{},
				RankPoint:                   0,
			},
		},
		{
			Name: "前日に入室した人",
			Input: InputDailyUpdateRankPoint{
				LastPenaltyImposedDays:      0,
				IsContinuousActive:          true,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -1),
				RankPoint:                   100,
				LastEntered:                 jstNow.AddDate(0, 0, -1),
				LastExited:                  jstNow.AddDate(0, 0, -1).Add(time.Minute * 120),
				JstNow:                      jstNow,
			},
			Output: OutputDailyUpdateRankPoint{
				LastPenaltyImposedDays:      0,
				IsContinuousActive:          true,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -1),
				RankPoint:                   100,
			},
		},
		{
			Name: "一昨日から入室してる人",
			Input: InputDailyUpdateRankPoint{
				LastPenaltyImposedDays:      0,
				IsContinuousActive:          true,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -3),
				RankPoint:                   100,
				LastEntered:                 jstNow.AddDate(0, 0, -1),
				LastExited:                  jstNow.AddDate(0, 0, -1).Add(time.Minute * 30),
				JstNow:                      jstNow,
			},
			Output: OutputDailyUpdateRankPoint{
				LastPenaltyImposedDays:      0,
				IsContinuousActive:          true,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -3),
				RankPoint:                   100,
			},
		},
		{
			Name: "昨日から入室しなくなった人",
			Input: InputDailyUpdateRankPoint{
				LastPenaltyImposedDays:      0,
				IsContinuousActive:          true,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -3),
				RankPoint:                   100,
				LastEntered:                 jstNow.AddDate(0, 0, -2),
				LastExited:                  jstNow.AddDate(0, 0, -2),
				JstNow:                      jstNow,
			},
			Output: OutputDailyUpdateRankPoint{
				LastPenaltyImposedDays:      0,
				IsContinuousActive:          false,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -2),
				RankPoint:                   100,
			},
		},
		{
			Name: "一昨日から入室しなくなった人",
			Input: InputDailyUpdateRankPoint{
				LastPenaltyImposedDays:      0,
				IsContinuousActive:          false,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -2),
				RankPoint:                   100,
				LastEntered:                 jstNow.AddDate(0, 0, -3),
				LastExited:                  jstNow.AddDate(0, 0, -3).Add(time.Minute * 30),
				JstNow:                      jstNow,
			},
			Output: OutputDailyUpdateRankPoint{
				LastPenaltyImposedDays:      0,
				IsContinuousActive:          false,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -2),
				RankPoint:                   100,
			},
		},
		{
			Name: "今日入室した人",
			Input: InputDailyUpdateRankPoint{
				LastPenaltyImposedDays:      0,
				IsContinuousActive:          false,
				CurrentActivityStateStarted: time.Time{},
				RankPoint:                   100,
				LastEntered:                 jstNow,
				LastExited:                  time.Time{},
				JstNow:                      jstNow,
			},
			Output: OutputDailyUpdateRankPoint{
				LastPenaltyImposedDays:      0,
				IsContinuousActive:          true,
				CurrentActivityStateStarted: time.Time{},
				RankPoint:                   100,
			},
		},
		{
			Name: "3日間入室しなかった人（ペナルティ適用）",
			Input: InputDailyUpdateRankPoint{
				LastPenaltyImposedDays:      0,
				IsContinuousActive:          false,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -3),
				RankPoint:                   100,
				LastEntered:                 jstNow.AddDate(0, 0, -3),
				LastExited:                  jstNow.AddDate(0, 0, -3),
				JstNow:                      jstNow,
			},
			Output: OutputDailyUpdateRankPoint{
				LastPenaltyImposedDays:      3,
				IsContinuousActive:          false,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -3),
				RankPoint:                   80, // 100 * 0.8 (3日間のペナルティ)
			},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.Name, func(t *testing.T) {
			in := testCase.Input
			lastPenaltyImposedDays, isContinuousActive, currentActivityStateStarted, rankPoint, err := DailyUpdateRankPoint(in.LastPenaltyImposedDays, in.IsContinuousActive, in.CurrentActivityStateStarted, in.RankPoint, in.LastEntered, in.LastExited, in.JstNow)
			assert.NoError(t, err)
			resultOutput := OutputDailyUpdateRankPoint{
				LastPenaltyImposedDays:      lastPenaltyImposedDays,
				IsContinuousActive:          isContinuousActive,
				CurrentActivityStateStarted: currentActivityStateStarted,
				RankPoint:                   rankPoint,
			}
			assert.Equal(t, testCase.Output, resultOutput)
		})
	}
}

func TestLastActiveAt(t *testing.T) {
	TIME1 := time.Date(2020, 1, 1, 0, 0, 0, 0, timeutil.JapanLocation())
	TIME2 := time.Date(2020, 1, 2, 0, 0, 0, 0, timeutil.JapanLocation())
	TIME3 := time.Date(2020, 1, 3, 0, 0, 0, 0, timeutil.JapanLocation())

	type args struct {
		lastEntered time.Time
		lastExited  time.Time
		now         time.Time
	}
	tests := []struct {
		name string
		args args
		want time.Time
	}{
		{
			name: "退室している",
			args: args{
				lastEntered: TIME1,
				lastExited:  TIME2,
				now:         TIME3,
			},
			want: TIME2,
		},
		{
			name: "現在入室中",
			args: args{
				lastEntered: TIME2,
				lastExited:  TIME1,
				now:         TIME3,
			},
			want: TIME3,
		},
		{
			name: "アクティビティ記録なし",
			args: args{
				lastEntered: time.Time{},
				lastExited:  time.Time{},
				now:         TIME3,
			},
			want: time.Time{},
		},
		{
			name: "（基本ないけど）入室と退室が同じ時間",
			args: args{
				lastEntered: TIME1,
				lastExited:  TIME1,
				now:         TIME3,
			},
			want: TIME1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := LastActiveAt(tt.args.lastEntered, tt.args.lastExited, tt.args.now)
			assert.Equal(t, tt.want, result, "LastActiveAt(%v, %v, %v)", tt.args.lastEntered, tt.args.lastExited, tt.args.now)
		})
	}
}

// inactivityTestNow は休み日数のテストで使う固定の基準時刻。
var inactivityTestNow = time.Date(2026, time.December, 18, 10, 0, 0, 0, timeutil.JapanLocation())

func TestCalcContinuousInactiveDays(t *testing.T) {
	tests := []struct {
		name          string
		lastActiveAt  time.Time
		expectedDays  int
		expectedError bool
	}{
		{
			name:          "1日間非アクティブ",
			lastActiveAt:  inactivityTestNow.AddDate(0, 0, -1),
			expectedDays:  1,
			expectedError: false,
		},
		{
			name:          "3日間非アクティブ",
			lastActiveAt:  inactivityTestNow.AddDate(0, 0, -3),
			expectedDays:  3,
			expectedError: false,
		},
		{
			name:          "7日間非アクティブ",
			lastActiveAt:  inactivityTestNow.AddDate(0, 0, -7),
			expectedDays:  7,
			expectedError: false,
		},
		{
			name:          "30日間非アクティブ",
			lastActiveAt:  inactivityTestNow.AddDate(0, 0, -30),
			expectedDays:  30,
			expectedError: false,
		},
		{
			name:          "未来の日付（エラーケース）",
			lastActiveAt:  inactivityTestNow.AddDate(0, 0, 1),
			expectedDays:  0,
			expectedError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			days, err := CalcContinuousInactiveDays(tt.lastActiveAt, inactivityTestNow)

			if tt.expectedError {
				assert.Error(t, err)
				return
			}

			assert.NoError(t, err)
			assert.Equal(t, tt.expectedDays, days)
		})
	}
}

func TestCalcContinuousActiveDays(t *testing.T) {
	jstNow := timeutil.JstNow()

	tests := []struct {
		name                     string
		yesterdayContinuedActive bool
		currentStateStarted      time.Time
		lastActiveAt             time.Time
		expectedDays             int
		expectedError            bool
	}{
		{
			name:                     "昨日まで2日連続アクティブ->昨日までの連続日数を返す",
			yesterdayContinuedActive: true,
			currentStateStarted:      jstNow.AddDate(0, 0, -2),
			lastActiveAt:             jstNow.AddDate(0, 0, -1),
			expectedDays:             1,
			expectedError:            false,
		},
		{
			name:                     "2日連続アクティブ",
			yesterdayContinuedActive: true,
			currentStateStarted:      jstNow.AddDate(0, 0, -1),
			lastActiveAt:             jstNow,
			expectedDays:             1,
			expectedError:            false,
		},
		{
			name:                     "4日連続アクティブ",
			yesterdayContinuedActive: true,
			currentStateStarted:      jstNow.AddDate(0, 0, -3),
			lastActiveAt:             jstNow,
			expectedDays:             3,
			expectedError:            false,
		},
		{
			name:                     "未来の開始日（エラーケース）",
			yesterdayContinuedActive: true,
			currentStateStarted:      jstNow.AddDate(0, 0, 1),
			lastActiveAt:             jstNow,
			expectedDays:             0,
			expectedError:            true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			days, err := CalcContinuousActiveDays(tt.yesterdayContinuedActive, tt.currentStateStarted, tt.lastActiveAt)

			if tt.expectedError {
				assert.Error(t, err)
				return
			}

			assert.NoError(t, err)
			assert.Equal(t, tt.expectedDays, days)
		})
	}
}

func TestMagnificationByRP(t *testing.T) {
	tests := []struct {
		name     string
		rp       int
		expected float64
	}{
		{
			name:     "RP 0",
			rp:       0,
			expected: 1.0,
		},
		{
			name:     "RP 9999",
			rp:       9999,
			expected: 1.0,
		},
		{
			name:     "RP 10000",
			rp:       10000,
			expected: 1.0,
		},
		{
			name:     "RP 19999",
			rp:       19999,
			expected: 1.0,
		},
		{
			name:     "RP 20000",
			rp:       20000,
			expected: 0.95,
		},
		{
			name:     "RP 29999",
			rp:       29999,
			expected: 0.95,
		},
		{
			name:     "RP 30000",
			rp:       30000,
			expected: 0.9,
		},
		{
			name:     "RP 39999",
			rp:       39999,
			expected: 0.9,
		},
		{
			name:     "RP 40000",
			rp:       40000,
			expected: 0.8,
		},
		{
			name:     "RP 49999",
			rp:       49999,
			expected: 0.8,
		},
		{
			name:     "RP 50000",
			rp:       50000,
			expected: 0.7,
		},
		{
			name:     "RP 59999",
			rp:       59999,
			expected: 0.7,
		},
		{
			name:     "RP 60000",
			rp:       60000,
			expected: 0.6,
		},
		{
			name:     "RP 69999",
			rp:       69999,
			expected: 0.6,
		},
		{
			name:     "RP 70000",
			rp:       70000,
			expected: 0.5,
		},
		{
			name:     "RP 79999",
			rp:       79999,
			expected: 0.5,
		},
		{
			name:     "RP 80000",
			rp:       80000,
			expected: 0.4,
		},
		{
			name:     "RP 89999",
			rp:       89999,
			expected: 0.4,
		},
		{
			name:     "RP 90000",
			rp:       90000,
			expected: 0.3,
		},
		{
			name:     "RP 99999",
			rp:       99999,
			expected: 0.3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := MagnificationByRP(tt.rp)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestPenaltyMagnificationByInactiveDays(t *testing.T) {
	tests := []struct {
		name                  string
		inactiveDays          int
		expectedMagnification float64
		expectedDays          int
	}{
		{
			name:                  "0日間非アクティブ",
			inactiveDays:          0,
			expectedMagnification: 1.0,
			expectedDays:          0,
		},
		{
			name:                  "1日間非アクティブ",
			inactiveDays:          1,
			expectedMagnification: 1.0,
			expectedDays:          0,
		},
		{
			name:                  "2日間非アクティブ",
			inactiveDays:          2,
			expectedMagnification: 1.0,
			expectedDays:          0,
		},
		{
			name:                  "3日間非アクティブ",
			inactiveDays:          3,
			expectedMagnification: 0.8,
			expectedDays:          3,
		},
		{
			name:                  "6日間非アクティブ",
			inactiveDays:          6,
			expectedMagnification: 0.8,
			expectedDays:          3,
		},
		{
			name:                  "7日間非アクティブ",
			inactiveDays:          7,
			expectedMagnification: 0.5,
			expectedDays:          7,
		},
		{
			name:                  "29日間非アクティブ",
			inactiveDays:          29,
			expectedMagnification: 0.5,
			expectedDays:          7,
		},
		{
			name:                  "30日間非アクティブ",
			inactiveDays:          30,
			expectedMagnification: 0.0,
			expectedDays:          30,
		},
		{
			name:                  "31日間非アクティブ",
			inactiveDays:          31,
			expectedMagnification: 0.0,
			expectedDays:          30,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			magnification, days := PenaltyMagnificationByInactiveDays(tt.inactiveDays)
			assert.Equal(t, tt.expectedMagnification, magnification)
			assert.Equal(t, tt.expectedDays, days)
		})
	}
}

func TestApplyRPRange(t *testing.T) {
	tests := []struct {
		name     string
		rp       int
		expected int
	}{
		{
			name:     "マイナスのRP",
			rp:       -100,
			expected: 0,
		},
		{
			name:     "ゼロRP",
			rp:       0,
			expected: 0,
		},
		{
			name:     "通常のRP",
			rp:       50000,
			expected: 50000,
		},
		{
			name:     "最大RP",
			rp:       99999,
			expected: 99999,
		},
		{
			name:     "最大RPを超える",
			rp:       100000,
			expected: 99999,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := ApplyRPRange(tt.rp)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestCalcNewRPContinuousInactivity(t *testing.T) {
	tests := []struct {
		name                   string
		previousRP             int
		lastActiveAt           time.Time
		lastPenaltyImposedDays int
		expectedRP             int
		expectedDays           int
		expectedError          bool
	}{
		{
			name:                   "ペナルティ不要 - 同日",
			previousRP:             100,
			lastActiveAt:           inactivityTestNow,
			lastPenaltyImposedDays: 0,
			expectedRP:             100,
			expectedDays:           0,
			expectedError:          false,
		},
		{
			name:                   "ペナルティ不要 - 既に適用済み",
			previousRP:             100,
			lastActiveAt:           inactivityTestNow.AddDate(0, 0, -3),
			lastPenaltyImposedDays: 3,
			expectedRP:             100,
			expectedDays:           3,
			expectedError:          false,
		},
		{
			name:                   "3日間ペナルティ",
			previousRP:             100,
			lastActiveAt:           inactivityTestNow.AddDate(0, 0, -3),
			lastPenaltyImposedDays: 0,
			expectedRP:             80, // 100 * 0.8
			expectedDays:           3,
			expectedError:          false,
		},
		{
			name:                   "7日間ペナルティ",
			previousRP:             100,
			lastActiveAt:           inactivityTestNow.AddDate(0, 0, -7),
			lastPenaltyImposedDays: 0,
			expectedRP:             50, // 100 * 0.5
			expectedDays:           7,
			expectedError:          false,
		},
		{
			name:                   "30日間ペナルティ",
			previousRP:             100,
			lastActiveAt:           inactivityTestNow.AddDate(0, 0, -30),
			lastPenaltyImposedDays: 0,
			expectedRP:             0, // 100 * 0.0
			expectedDays:           30,
			expectedError:          false,
		},
		{
			name:                   "エラーケース - lastPenaltyImposedDays > inactiveDays",
			previousRP:             100,
			lastActiveAt:           inactivityTestNow.AddDate(0, 0, -3),
			lastPenaltyImposedDays: 5,
			expectedRP:             0,
			expectedDays:           0,
			expectedError:          true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rp, days, err := CalcNewRPContinuousInactivity(tt.previousRP, tt.lastActiveAt, inactivityTestNow, tt.lastPenaltyImposedDays)

			if tt.expectedError {
				assert.Error(t, err)
				return
			}

			assert.NoError(t, err)
			assert.Equal(t, tt.expectedRP, rp)
			assert.Equal(t, tt.expectedDays, days)
		})
	}
}

// 休みが続く間、段（3日・7日・30日）ごとに一度だけ減る。段の間の日（4〜6日目など）では減らない。
func TestCalcNewRPContinuousInactivity_AppliesOncePerTierWhenRunDaily(t *testing.T) {
	const initialRP = 1000
	rp, lastPenaltyImposedDays := initialRP, 0
	var gotRP, gotStored []int
	for inactiveDays := 0; inactiveDays <= 35; inactiveDays++ {
		lastActiveAt := inactivityTestNow.AddDate(0, 0, -inactiveDays)
		var err error
		rp, lastPenaltyImposedDays, err = CalcNewRPContinuousInactivity(rp, lastActiveAt, inactivityTestNow, lastPenaltyImposedDays)
		assert.NoError(t, err, "inactiveDays=%d", inactiveDays)
		gotRP = append(gotRP, rp)
		gotStored = append(gotStored, lastPenaltyImposedDays)
	}

	wantRP := make([]int, 0, 36)
	wantStored := make([]int, 0, 36)
	for inactiveDays := 0; inactiveDays <= 35; inactiveDays++ {
		switch {
		case inactiveDays >= 30:
			wantRP, wantStored = append(wantRP, 0), append(wantStored, 30)
		case inactiveDays >= 7:
			wantRP, wantStored = append(wantRP, 400), append(wantStored, 7) // 1000 * 0.8 * 0.5
		case inactiveDays >= 3:
			wantRP, wantStored = append(wantRP, 800), append(wantStored, 3) // 1000 * 0.8
		default:
			wantRP, wantStored = append(wantRP, 1000), append(wantStored, 0)
		}
	}
	assert.Equal(t, wantRP, gotRP)
	assert.Equal(t, wantStored, gotStored)
}

func TestCalcNewRPContinuousInactivity_Idempotent(t *testing.T) {
	tests := []struct {
		name                   string
		inactiveDays           int
		previousRP             int
		lastPenaltyImposedDays int
		wantRP                 int
		wantStored             int
	}{
		{name: "同じ日に2回動いても3日目の倍率は一度だけ", inactiveDays: 3, previousRP: 800, lastPenaltyImposedDays: 3, wantRP: 800, wantStored: 3},
		{name: "段の間の日（4日目）は適用済みの段のまま", inactiveDays: 4, previousRP: 800, lastPenaltyImposedDays: 3, wantRP: 800, wantStored: 3},
		{name: "段の間の日（29日目）は適用済みの段のまま", inactiveDays: 29, previousRP: 400, lastPenaltyImposedDays: 7, wantRP: 400, wantStored: 7},
		{name: "30日を超えても0のまま", inactiveDays: 100, previousRP: 0, lastPenaltyImposedDays: 30, wantRP: 0, wantStored: 30},
		// 日次処理が止まっていて、2日目の次に7日目で動いた場合。飛ばした3日目の段（0.8倍）はさかのぼらず、
		// いまの段（7日目の0.5倍）だけをかける。
		{name: "2日目の次に7日目で動いたら7日目の倍率だけをかける", inactiveDays: 7, previousRP: 100, lastPenaltyImposedDays: 0, wantRP: 50, wantStored: 7},
		{name: "3日目の次に30日目で動いたら30日目の倍率をかける", inactiveDays: 30, previousRP: 800, lastPenaltyImposedDays: 3, wantRP: 0, wantStored: 30},
		// 反映前に保存された、段の間の値が残っていても二重にかけず、次の段には進める。
		{name: "段の間の古い保存値（5）でも5日目は減らさない", inactiveDays: 5, previousRP: 800, lastPenaltyImposedDays: 5, wantRP: 800, wantStored: 5},
		{name: "段の間の古い保存値（5）から7日目で次の段に進む", inactiveDays: 7, previousRP: 800, lastPenaltyImposedDays: 5, wantRP: 400, wantStored: 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lastActiveAt := inactivityTestNow.AddDate(0, 0, -tt.inactiveDays)
			rp, stored, err := CalcNewRPContinuousInactivity(tt.previousRP, lastActiveAt, inactivityTestNow, tt.lastPenaltyImposedDays)
			assert.NoError(t, err)
			assert.Equal(t, tt.wantRP, rp)
			assert.Equal(t, tt.wantStored, stored)
		})
	}
}

// 日次処理（DailyUpdateRankPoint）を通しても、休みの間は段ごとに一度だけ減り、
// 途中で入室して戻ったあと再び休むと、新しい休みとして段が最初から数えられる。
func TestDailyUpdateRankPoint_PenaltyOncePerTierAndResetOnReturn(t *testing.T) {
	jstNow := timeutil.JstNow()
	// lastExited を基準に、offsetDays 日後の日次処理を1回流す。
	run := func(rp, stored int, isActive bool, started, lastExited time.Time, daysSinceExit int) (int, int, bool, time.Time) {
		storedOut, active, startedOut, rpOut, err := DailyUpdateRankPoint(
			stored, isActive, started, rp, lastExited.Add(-time.Hour), lastExited, jstNow)
		assert.NoError(t, err, "daysSinceExit=%d", daysSinceExit)
		return rpOut, storedOut, active, startedOut
	}

	rp, stored, active := 1000, 0, true
	started := jstNow.AddDate(0, 0, -10)
	var got []int
	for d := 1; d <= 10; d++ {
		lastExited := jstNow.AddDate(0, 0, -d)
		rp, stored, active, started = run(rp, stored, active, started, lastExited, d)
		got = append(got, rp)
	}
	assert.Equal(t, []int{1000, 1000, 800, 800, 800, 800, 400, 400, 400, 400}, got)
	assert.False(t, active)
	assert.Equal(t, 7, stored)

	// 10日目に入室して戻る: 入室時に保存値は 0 へ戻り、active になる。
	stored, active = 0, true
	started = jstNow.AddDate(0, 0, -1)
	rp, stored, active, started = run(rp, stored, active, started, jstNow.AddDate(0, 0, -1), 1)
	assert.Equal(t, 400, rp)
	assert.Equal(t, 0, stored)
	assert.True(t, active)

	// また3日休むと、3日目の倍率が新しい休みとして一度だけかかる。同じ状態で重ねて流しても変わらない。
	for range 2 {
		rp, stored, active, started = run(rp, stored, active, started, jstNow.AddDate(0, 0, -3), 3)
	}
	assert.Equal(t, 320, rp) // 400 * 0.8
	assert.Equal(t, 3, stored)
}

// 休み日数は渡した基準時刻から数える。72・168・720時間の境目は、1ナノ秒前と丁度で分かれる。
func TestCalcNewRPContinuousInactivity_BoundaryAtFixedNow(t *testing.T) {
	tests := []struct {
		name       string
		inactive   time.Duration
		previousRP int
		stored     int
		wantRP     int
		wantStored int
	}{
		{name: "72時間の1ナノ秒前は減らさない", inactive: 72*time.Hour - time.Nanosecond, previousRP: 1000, stored: 0, wantRP: 1000, wantStored: 0},
		{name: "72時間丁度で0.8倍", inactive: 72 * time.Hour, previousRP: 1000, stored: 0, wantRP: 800, wantStored: 3},
		{name: "168時間の1ナノ秒前は3日目の段のまま", inactive: 168*time.Hour - time.Nanosecond, previousRP: 800, stored: 3, wantRP: 800, wantStored: 3},
		{name: "168時間丁度で7日目の段（0.5倍）", inactive: 168 * time.Hour, previousRP: 800, stored: 3, wantRP: 400, wantStored: 7},
		{name: "720時間の1ナノ秒前は7日目の段のまま", inactive: 720*time.Hour - time.Nanosecond, previousRP: 400, stored: 7, wantRP: 400, wantStored: 7},
		{name: "720時間丁度で0", inactive: 720 * time.Hour, previousRP: 400, stored: 7, wantRP: 0, wantStored: 30},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rp, stored, err := CalcNewRPContinuousInactivity(tt.previousRP, inactivityTestNow.Add(-tt.inactive), inactivityTestNow, tt.stored)
			assert.NoError(t, err)
			assert.Equal(t, tt.wantRP, rp)
			assert.Equal(t, tt.wantStored, stored)
		})
	}
}

// バッチの基準時刻より後に退室した人（処理中の退室）は、エラーにせずactiveとして扱う。
func TestDailyUpdateRankPoint_ExitAfterBatchNowIsActive(t *testing.T) {
	stored, active, _, rp, err := DailyUpdateRankPoint(3, false, time.Time{}, 800,
		inactivityTestNow.Add(-time.Hour), inactivityTestNow.Add(time.Minute), inactivityTestNow)
	assert.NoError(t, err)
	assert.True(t, active)
	assert.Equal(t, 0, stored)
	assert.Equal(t, 800, rp)
}
