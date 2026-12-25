package utils

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"app.modules/core/timeutil"
)

type InputDailyUpdateRankPoint struct {
	IsContinuousActive          bool
	CurrentActivityStateStarted time.Time
	LastEntered                 time.Time
	LastExited                  time.Time
	IsInRoom                    bool
	JstNow                      time.Time
}

type OutputDailyUpdateRankPoint struct {
	IsContinuousActive          bool
	CurrentActivityStateStarted time.Time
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
				IsContinuousActive:          false,
				CurrentActivityStateStarted: time.Time{},
				LastEntered:                 time.Time{},
				LastExited:                  time.Time{},
				JstNow:                      jstNow,
			},
			Output: OutputDailyUpdateRankPoint{
				IsContinuousActive:          false,
				CurrentActivityStateStarted: time.Time{},
			},
		},
		{
			Name: "前日に入室した人",
			Input: InputDailyUpdateRankPoint{
				IsContinuousActive:          true,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -1),
				LastEntered:                 jstNow.AddDate(0, 0, -1),
				LastExited:                  jstNow.AddDate(0, 0, -1).Add(time.Minute * 120),
				JstNow:                      jstNow,
			},
			Output: OutputDailyUpdateRankPoint{
				IsContinuousActive:          true,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -1),
			},
		},
		{
			Name: "一昨日から入室してる人",
			Input: InputDailyUpdateRankPoint{
				IsContinuousActive:          true,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -3),
				LastEntered:                 jstNow.AddDate(0, 0, -1),
				LastExited:                  jstNow.AddDate(0, 0, -1).Add(time.Minute * 30),
				JstNow:                      jstNow,
			},
			Output: OutputDailyUpdateRankPoint{
				IsContinuousActive:          true,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -3),
			},
		},
		{
			Name: "昨日から入室しなくなった人",
			Input: InputDailyUpdateRankPoint{
				IsContinuousActive:          true,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -3),
				LastEntered:                 jstNow.AddDate(0, 0, -2),
				LastExited:                  jstNow.AddDate(0, 0, -2),
				JstNow:                      jstNow,
			},
			Output: OutputDailyUpdateRankPoint{
				IsContinuousActive:          false,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -2),
			},
		},
		{
			Name: "一昨日から入室しなくなった人",
			Input: InputDailyUpdateRankPoint{
				IsContinuousActive:          false,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -2),
				LastEntered:                 jstNow.AddDate(0, 0, -3),
				LastExited:                  jstNow.AddDate(0, 0, -3).Add(time.Minute * 30),
				JstNow:                      jstNow,
			},
			Output: OutputDailyUpdateRankPoint{
				IsContinuousActive:          false,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -2),
			},
		},
		{
			Name: "今日入室した人",
			Input: InputDailyUpdateRankPoint{
				IsContinuousActive:          false,
				CurrentActivityStateStarted: time.Time{},
				LastEntered:                 jstNow,
				LastExited:                  time.Time{},
				JstNow:                      jstNow,
			},
			Output: OutputDailyUpdateRankPoint{
				IsContinuousActive:          true,
				CurrentActivityStateStarted: time.Time{},
			},
		},
		{
			Name: "3日間入室しなかった人（RPは減らない）",
			Input: InputDailyUpdateRankPoint{
				IsContinuousActive:          false,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -3),
				LastEntered:                 jstNow.AddDate(0, 0, -3),
				LastExited:                  jstNow.AddDate(0, 0, -3),
				JstNow:                      jstNow,
			},
			Output: OutputDailyUpdateRankPoint{
				IsContinuousActive:          false,
				CurrentActivityStateStarted: jstNow.AddDate(0, 0, -3),
			},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.Name, func(t *testing.T) {
			in := testCase.Input
			isContinuousActive, currentActivityStateStarted := DailyUpdateRankPoint(in.IsContinuousActive, in.CurrentActivityStateStarted, in.LastEntered, in.LastExited, in.IsInRoom, in.JstNow)
			resultOutput := OutputDailyUpdateRankPoint{
				IsContinuousActive:          isContinuousActive,
				CurrentActivityStateStarted: currentActivityStateStarted,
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
		isInRoom    bool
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
			name: "席の移動の後、いまも入室中（入室と退室が同じ時刻で、席がある）",
			args: args{
				lastEntered: TIME1,
				lastExited:  TIME1,
				isInRoom:    true,
				now:         TIME3,
			},
			want: TIME3,
		},
		{
			name: "記録のない利用者は、席の有無を渡しても活動なし",
			args: args{
				isInRoom: true,
				now:      TIME3,
			},
			want: time.Time{},
		},
		{
			name: "入室と退室が同じ時刻で、席がない",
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
			result := LastActiveAt(tt.args.lastEntered, tt.args.lastExited, tt.args.isInRoom, tt.args.now)
			assert.Equal(t, tt.want, result, "LastActiveAt(%v, %v, %v)", tt.args.lastEntered, tt.args.lastExited, tt.args.now)
		})
	}
}

func TestDailyUpdateRankPoint_ContinuousStateStableWhileResting(t *testing.T) {
	jstNow := timeutil.JstNow()
	lastExited := jstNow.AddDate(0, 0, -40)
	started := lastExited.AddDate(0, 0, -5)
	active, state := true, started
	for restDays := 0; restDays <= 35; restDays++ {
		now := lastExited.AddDate(0, 0, restDays)
		active, state = DailyUpdateRankPoint(active, state, lastExited.Add(-time.Hour), lastExited, false, now)
		if restDays <= 1 {
			assert.True(t, active, "restDays=%d: 昨日か今日までは連続中", restDays)
			assert.Equal(t, started, state, "restDays=%d", restDays)
			continue
		}
		assert.False(t, active, "restDays=%d", restDays)
		assert.Equal(t, lastExited, state, "restDays=%d: 最後に活動した時刻が休みの開始", restDays)
	}
}
