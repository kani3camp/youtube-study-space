package timeutil

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestSecondsOfDay(t *testing.T) {
	tests := []struct {
		name            string
		inputTime       time.Time
		expectedSeconds int
	}{
		{
			name:      "Time with hours, minutes, and seconds",
			inputTime: time.Date(2021, 1, 1, 3, 40, 4, 0, JapanLocation()),
			expectedSeconds: int((time.Duration(3)*time.Hour +
				time.Duration(40)*time.Minute +
				time.Duration(4)*time.Second).Seconds()),
		},
		{
			name:            "Midnight (0 seconds)",
			inputTime:       time.Date(2021, 10, 1, 0, 0, 0, 0, JapanLocation()),
			expectedSeconds: 0,
		},
		{
			name:            "Noon",
			inputTime:       time.Date(2021, 10, 1, 12, 0, 0, 0, JapanLocation()),
			expectedSeconds: int((time.Duration(12) * time.Hour).Seconds()),
		},
		{
			name:            "End of day",
			inputTime:       time.Date(2021, 10, 1, 23, 59, 59, 0, JapanLocation()),
			expectedSeconds: int((time.Duration(23)*time.Hour + time.Duration(59)*time.Minute + time.Duration(59)*time.Second).Seconds()),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			seconds := SecondsOfDay(tt.inputTime)
			assert.Equal(t, tt.expectedSeconds, seconds)
		})
	}
}

func TestDurationToString(t *testing.T) {
	tests := []struct {
		name     string
		input    time.Duration
		expected string
	}{
		{
			name:     "Zero duration",
			input:    time.Duration(0),
			expected: "0分",
		},
		{
			name:     "Minutes only",
			input:    1 * time.Minute,
			expected: "1分",
		},
		{
			name:     "Hours with zero minutes",
			input:    1 * time.Hour,
			expected: "1時間0分",
		},
		{
			name:     "Hours and minutes with seconds (seconds ignored)",
			input:    1*time.Hour + 1*time.Minute + 1*time.Second,
			expected: "1時間1分",
		},
		{
			name:     "Hours and minutes with milliseconds (milliseconds ignored)",
			input:    1*time.Hour + 1*time.Minute + 1*time.Second + 1*time.Millisecond,
			expected: "1時間1分",
		},
		{
			name:     "Multiple hours with minutes",
			input:    24*time.Hour + 1*time.Minute,
			expected: "24時間1分",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := DurationToString(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestNoNegativeDuration(t *testing.T) {
	tests := []struct {
		name     string
		input    time.Duration
		expected time.Duration
	}{
		{
			name:     "Positive duration",
			input:    10 * time.Minute,
			expected: 10 * time.Minute,
		},
		{
			name:     "Zero duration",
			input:    0,
			expected: 0,
		},
		{
			name:     "Negative duration",
			input:    -5 * time.Minute,
			expected: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := NoNegativeDuration(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestDateEqualJST(t *testing.T) {
	tests := []struct {
		name     string
		date1    time.Time
		date2    time.Time
		expected bool
	}{
		{
			name:     "Same date",
			date1:    time.Date(2021, 1, 1, 12, 30, 0, 0, JapanLocation()),
			date2:    time.Date(2021, 1, 1, 18, 45, 0, 0, JapanLocation()),
			expected: true,
		},
		{
			name:     "Different date",
			date1:    time.Date(2021, 1, 1, 23, 59, 59, 0, JapanLocation()),
			date2:    time.Date(2021, 1, 2, 0, 0, 0, 0, JapanLocation()),
			expected: false,
		},
		{
			name:     "Different month",
			date1:    time.Date(2021, 1, 1, 12, 0, 0, 0, JapanLocation()),
			date2:    time.Date(2021, 2, 1, 12, 0, 0, 0, JapanLocation()),
			expected: false,
		},
		{
			name:     "Different year",
			date1:    time.Date(2021, 1, 1, 12, 0, 0, 0, JapanLocation()),
			date2:    time.Date(2022, 1, 1, 12, 0, 0, 0, JapanLocation()),
			expected: false,
		},
		{
			name:     "Zero time values",
			date1:    time.Time{},
			date2:    time.Time{},
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := DateEqualJST(tt.date1, tt.date2)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestOverlapInJSTDay(t *testing.T) {
	jst := JapanLocation()
	tests := []struct {
		name     string
		start    time.Time
		end      time.Time
		anchor   time.Time
		expected time.Duration
	}{
		{
			name:     "full segment inside same JST day",
			start:    time.Date(2021, 10, 1, 10, 0, 0, 0, jst),
			end:      time.Date(2021, 10, 1, 11, 0, 0, 0, jst),
			anchor:   time.Date(2021, 10, 1, 10, 30, 0, 0, jst),
			expected: time.Hour,
		},
		{
			name:     "cross midnight overlap on anchor day only",
			start:    time.Date(2021, 10, 1, 23, 0, 0, 0, jst),
			end:      time.Date(2021, 10, 2, 2, 0, 0, 0, jst),
			anchor:   time.Date(2021, 10, 2, 1, 0, 0, 0, jst),
			expected: 2 * time.Hour,
		},
		{
			name:     "no overlap segment entirely before anchor day",
			start:    time.Date(2021, 10, 1, 8, 0, 0, 0, jst),
			end:      time.Date(2021, 10, 1, 9, 0, 0, 0, jst),
			anchor:   time.Date(2021, 10, 2, 12, 0, 0, 0, jst),
			expected: 0,
		},
		{
			name:     "invalid range start after end",
			start:    time.Date(2021, 10, 1, 12, 0, 0, 0, jst),
			end:      time.Date(2021, 10, 1, 11, 0, 0, 0, jst),
			anchor:   time.Date(2021, 10, 1, 10, 0, 0, 0, jst),
			expected: 0,
		},
		{
			name:     "cross midnight overlap on previous anchor day",
			start:    time.Date(2021, 10, 1, 23, 0, 0, 0, jst),
			end:      time.Date(2021, 10, 2, 2, 0, 0, 0, jst),
			anchor:   time.Date(2021, 10, 1, 12, 0, 0, 0, jst),
			expected: time.Hour,
		},
		{
			name:     "segment ending exactly at anchor day start has no overlap",
			start:    time.Date(2021, 10, 1, 23, 0, 0, 0, jst),
			end:      time.Date(2021, 10, 2, 0, 0, 0, 0, jst),
			anchor:   time.Date(2021, 10, 2, 12, 0, 0, 0, jst),
			expected: 0,
		},
		{
			name:     "segment starting exactly at next midnight has no overlap",
			start:    time.Date(2021, 10, 2, 0, 0, 0, 0, jst),
			end:      time.Date(2021, 10, 2, 1, 0, 0, 0, jst),
			anchor:   time.Date(2021, 10, 1, 12, 0, 0, 0, jst),
			expected: 0,
		},
		{
			name:     "utc timestamps are evaluated against JST day",
			start:    time.Date(2021, 10, 1, 14, 0, 0, 0, time.UTC), // JST 23:00
			end:      time.Date(2021, 10, 1, 17, 0, 0, 0, time.UTC), // JST 02:00 next day
			anchor:   time.Date(2021, 10, 2, 1, 0, 0, 0, jst),
			expected: 2 * time.Hour,
		},
		{
			name:     "sub-second overlap is kept",
			start:    time.Date(2021, 10, 1, 23, 59, 59, 0, jst),
			end:      time.Date(2021, 10, 2, 0, 0, 0, 1000, jst),
			anchor:   time.Date(2021, 10, 2, 12, 0, 0, 0, jst),
			expected: time.Microsecond,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := OverlapInJSTDay(tt.start, tt.end, tt.anchor)
			assert.Equal(t, tt.expected, got)
		})
	}
}

func TestIsBeforeJSTDayOf(t *testing.T) {
	loc := JapanLocation()
	midnight := time.Date(2026, 2, 2, 0, 0, 0, 0, loc)
	tests := []struct {
		name      string
		t         time.Time
		dayAnchor time.Time
		expected  bool
	}{
		{name: "0時の直前1秒以内で小数部が操作時刻より大きい", t: midnight.Add(-100 * time.Millisecond), dayAnchor: midnight.Add(time.Hour + 200*time.Millisecond), expected: true},
		{name: "0時の1ナノ秒前と0時ちょうど", t: midnight.Add(-time.Nanosecond), dayAnchor: midnight, expected: true},
		{name: "0時ちょうどは当日", t: midnight, dayAnchor: midnight.Add(time.Hour), expected: false},
		{name: "同じ時刻は当日", t: midnight, dayAnchor: midnight, expected: false},
		{name: "25時間前", t: midnight.Add(-23 * time.Hour), dayAnchor: midnight.Add(2 * time.Hour), expected: true},
		{name: "UTC表現でもJSTの日で判定する", t: midnight.Add(-time.Second).UTC(), dayAnchor: midnight.Add(time.Second).UTC(), expected: true},
		{name: "UTCの日付だけが変わる場合は当日", t: midnight.Add(8 * time.Hour).UTC(), dayAnchor: midnight.Add(10 * time.Hour).UTC(), expected: false},
		{name: "時計の逆行で翌日に始まっていても日またぎとしない", t: midnight.Add(100 * time.Millisecond), dayAnchor: midnight.Add(-100 * time.Millisecond), expected: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, IsBeforeJSTDayOf(tt.t, tt.dayAnchor))
		})
	}
}

func TestJapanLocation(t *testing.T) {
	loc := JapanLocation()
	assert.NotNil(t, loc)
	assert.Equal(t, "Asia/Tokyo", loc.String())
}

func TestJstNow(t *testing.T) {
	now := JstNow()
	assert.NotNil(t, now)
	// Verify it's in JST timezone
	assert.Equal(t, "Asia/Tokyo", now.Location().String())
}

func TestSecondsToHours(t *testing.T) {
	tests := []struct {
		name     string
		seconds  int
		expected int
	}{
		{
			name:     "Zero seconds",
			seconds:  0,
			expected: 0,
		},
		{
			name:     "One hour",
			seconds:  3600,
			expected: 1,
		},
		{
			name:     "Two hours",
			seconds:  7200,
			expected: 2,
		},
		{
			name:     "Truncation test",
			seconds:  3599,
			expected: 0,
		},
		{
			name:     "Multiple hours with remainder",
			seconds:  10800 + 1800, // 3.5 hours
			expected: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := SecondsToHours(tt.seconds)
			assert.Equal(t, tt.expected, result)
		})
	}
}
