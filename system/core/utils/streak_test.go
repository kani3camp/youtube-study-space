package utils

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"app.modules/core/timeutil"
)

func jstTime(year int, month time.Month, day, hour, minute int) time.Time {
	return time.Date(year, month, day, hour, minute, 0, 0, timeutil.JapanLocation())
}

// 連続の何日目かは、日本時間の日付の差で数える。時刻が何時でも、日付が変われば日数が進む。
func TestContinuousActiveDayNumber(t *testing.T) {
	tests := []struct {
		name    string
		started time.Time
		now     time.Time
		want    int
	}{
		{
			name:    "始まった日は1日目",
			started: jstTime(2026, time.December, 10, 9, 0),
			now:     jstTime(2026, time.December, 10, 9, 0),
			want:    1,
		},
		{
			name:    "始まった日の終わりまで1日目",
			started: jstTime(2026, time.December, 10, 0, 0),
			now:     jstTime(2026, time.December, 10, 23, 59),
			want:    1,
		},
		{
			name:    "23時に始まった連続を翌日の1時に数えると2日目（24時間は経っていない）",
			started: jstTime(2026, time.December, 10, 23, 0),
			now:     jstTime(2026, time.December, 11, 1, 0),
			want:    2,
		},
		{
			name:    "翌日0時ちょうどで2日目",
			started: jstTime(2026, time.December, 10, 9, 0),
			now:     jstTime(2026, time.December, 11, 0, 0),
			want:    2,
		},
		{
			name:    "朝に始まった連続を翌日の夜に数えても2日目",
			started: jstTime(2026, time.December, 10, 6, 0),
			now:     jstTime(2026, time.December, 11, 23, 59),
			want:    2,
		},
		{
			name:    "翌日の朝は、24時間経っていなくても2日目",
			started: jstTime(2026, time.December, 10, 18, 0),
			now:     jstTime(2026, time.December, 11, 7, 0),
			want:    2,
		},
		{
			name:    "月をまたぐ",
			started: jstTime(2026, time.November, 29, 12, 0),
			now:     jstTime(2026, time.December, 2, 12, 0),
			want:    4,
		},
		{
			name:    "年をまたぐ",
			started: jstTime(2026, time.December, 31, 23, 30),
			now:     jstTime(2027, time.January, 1, 0, 30),
			want:    2,
		},
		{
			name:    "うるう日をまたぐ",
			started: jstTime(2028, time.February, 28, 20, 0),
			now:     jstTime(2028, time.March, 1, 8, 0),
			want:    3,
		},
		{
			name:    "UTCで表した時刻でも日本時間の日付で数える",
			started: jstTime(2026, time.December, 10, 8, 0).UTC(), // UTCでは9日の23:00
			now:     jstTime(2026, time.December, 11, 8, 0).UTC(), // UTCでは10日の23:00
			want:    2,
		},
		{
			name:    "100日続いた翌日は101日目",
			started: jstTime(2026, time.September, 1, 12, 0),
			now:     jstTime(2026, time.December, 10, 12, 0),
			want:    101,
		},
		{
			name:    "開始が今より後の日付（時計のずれ）でも1日目を下回らない",
			started: jstTime(2026, time.December, 12, 12, 0),
			now:     jstTime(2026, time.December, 10, 12, 0),
			want:    1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ContinuousActiveDayNumber(tt.started, tt.now))
		})
	}
}
