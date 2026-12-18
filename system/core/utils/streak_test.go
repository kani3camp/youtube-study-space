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
// 数える終わりの日は、最後に活動した日（今日なら今日、昨日なら昨日）で決まる。
func TestContinuousActiveDayNumber(t *testing.T) {
	tests := []struct {
		name       string
		started    time.Time
		lastActive time.Time
		now        time.Time
		want       int
	}{
		{
			name:       "始まった日は1日目",
			started:    jstTime(2026, time.December, 10, 9, 0),
			lastActive: jstTime(2026, time.December, 10, 9, 0),
			now:        jstTime(2026, time.December, 10, 9, 0),
			want:       1,
		},
		{
			name:       "始まった日の終わりまで1日目",
			started:    jstTime(2026, time.December, 10, 0, 0),
			lastActive: jstTime(2026, time.December, 10, 12, 0),
			now:        jstTime(2026, time.December, 10, 23, 59),
			want:       1,
		},
		{
			name:       "23時に始まった連続を翌日の1時に数えると2日目（24時間は経っていない）",
			started:    jstTime(2026, time.December, 10, 23, 0),
			lastActive: jstTime(2026, time.December, 11, 0, 30),
			now:        jstTime(2026, time.December, 11, 1, 0),
			want:       2,
		},
		{
			name:       "翌日0時ちょうどに活動していれば2日目",
			started:    jstTime(2026, time.December, 10, 9, 0),
			lastActive: jstTime(2026, time.December, 11, 0, 0),
			now:        jstTime(2026, time.December, 11, 0, 0),
			want:       2,
		},
		{
			name:       "朝に始まった連続を翌日の夜に数えても2日目",
			started:    jstTime(2026, time.December, 10, 6, 0),
			lastActive: jstTime(2026, time.December, 11, 20, 0),
			now:        jstTime(2026, time.December, 11, 23, 59),
			want:       2,
		},
		{
			name:       "昨日まで来ていて今日はまだなら、昨日までの日数（今日の分は足さない）",
			started:    jstTime(2026, time.December, 10, 9, 0),
			lastActive: jstTime(2026, time.December, 12, 21, 0),
			now:        jstTime(2026, time.December, 13, 8, 0),
			want:       3,
		},
		{
			name:       "昨日だけ来ていた連続は、今日まだ来ていなくても1日目",
			started:    jstTime(2026, time.December, 12, 21, 0),
			lastActive: jstTime(2026, time.December, 12, 22, 0),
			now:        jstTime(2026, time.December, 13, 8, 0),
			want:       1,
		},
		{
			name:       "昨日の23時に退室した人を今日の0時に数えても、昨日までの日数",
			started:    jstTime(2026, time.December, 10, 9, 0),
			lastActive: jstTime(2026, time.December, 12, 23, 0),
			now:        jstTime(2026, time.December, 13, 0, 0),
			want:       3,
		},
		{
			name:       "最後に活動したのが一昨日なら、連続していない",
			started:    jstTime(2026, time.December, 10, 9, 0),
			lastActive: jstTime(2026, time.December, 11, 21, 0),
			now:        jstTime(2026, time.December, 13, 8, 0),
			want:       0,
		},
		{
			name:       "連続の状態が残ったままでも、最後が一昨日以前なら日数を出さない",
			started:    jstTime(2026, time.December, 1, 9, 0),
			lastActive: jstTime(2026, time.December, 3, 21, 0),
			now:        jstTime(2026, time.December, 20, 8, 0),
			want:       0,
		},
		{
			name:       "月をまたぐ",
			started:    jstTime(2026, time.November, 29, 12, 0),
			lastActive: jstTime(2026, time.December, 2, 9, 0),
			now:        jstTime(2026, time.December, 2, 12, 0),
			want:       4,
		},
		{
			name:       "年をまたぐ",
			started:    jstTime(2026, time.December, 31, 23, 30),
			lastActive: jstTime(2027, time.January, 1, 0, 10),
			now:        jstTime(2027, time.January, 1, 0, 30),
			want:       2,
		},
		{
			name:       "年をまたいで、昨日までの日数を数える",
			started:    jstTime(2026, time.December, 30, 12, 0),
			lastActive: jstTime(2026, time.December, 31, 20, 0),
			now:        jstTime(2027, time.January, 1, 9, 0),
			want:       2,
		},
		{
			name:       "うるう日をまたぐ",
			started:    jstTime(2028, time.February, 28, 20, 0),
			lastActive: jstTime(2028, time.March, 1, 7, 0),
			now:        jstTime(2028, time.March, 1, 8, 0),
			want:       3,
		},
		{
			name:       "UTCで表した時刻でも日本時間の日付で数える",
			started:    jstTime(2026, time.December, 10, 8, 0).UTC(), // UTCでは9日の23:00
			lastActive: jstTime(2026, time.December, 11, 7, 0).UTC(),
			now:        jstTime(2026, time.December, 11, 8, 0).UTC(), // UTCでは10日の23:00
			want:       2,
		},
		{
			name:       "100日続いた翌日は101日目",
			started:    jstTime(2026, time.September, 1, 12, 0),
			lastActive: jstTime(2026, time.December, 10, 11, 0),
			now:        jstTime(2026, time.December, 10, 12, 0),
			want:       101,
		},
		{
			name:       "開始が数える終わりの日より後（時計のずれ）でも1日目を下回らない",
			started:    jstTime(2026, time.December, 12, 12, 0),
			lastActive: jstTime(2026, time.December, 10, 12, 0),
			now:        jstTime(2026, time.December, 10, 12, 0),
			want:       1,
		},
		{
			name:       "最後に活動した日が今より後（時計のずれ）でも、今日までしか数えない",
			started:    jstTime(2026, time.December, 10, 12, 0),
			lastActive: jstTime(2026, time.December, 14, 12, 0),
			now:        jstTime(2026, time.December, 11, 12, 0),
			want:       2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ContinuousActiveDayNumber(tt.started, tt.lastActive, tt.now))
		})
	}
}

// 入室で連続の状態を置き直すかどうかの境目。昨日までは途切れていない（今日はまだ来ていないだけかもしれない）。
func TestContinuousActiveLapsed(t *testing.T) {
	now := jstTime(2026, time.December, 13, 0, 5)
	tests := []struct {
		name       string
		lastActive time.Time
		want       bool
	}{
		{"今日なら途切れていない", jstTime(2026, time.December, 13, 0, 1), false},
		{"昨日の0時ちょうどなら途切れていない", jstTime(2026, time.December, 12, 0, 0), false},
		{"昨日の終わりなら途切れていない", jstTime(2026, time.December, 12, 23, 59), false},
		{"一昨日の終わりなら途切れている", jstTime(2026, time.December, 11, 23, 59), true},
		{"もっと前なら途切れている", jstTime(2026, time.December, 1, 12, 0), true},
		{"活動の記録がない（ゼロ値）なら途切れている", time.Time{}, true},
		{"今より後（時計のずれ）なら途切れていない", jstTime(2026, time.December, 14, 12, 0), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ContinuousActiveLapsed(tt.lastActive, now))
		})
	}
}
