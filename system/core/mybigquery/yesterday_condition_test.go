package mybigquery

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// 連続する2日の対象は、すき間も重なりもなく0時で分かれる。
func TestYesterdayConditionSplitsAtJSTMidnight(t *testing.T) {
	// 2027-01-01 00:03 と 2027-01-02 00:03（JST）を、UTC の時刻で渡す。
	first := time.Date(2026, 12, 31, 15, 3, 0, 0, time.UTC)

	assert.Equal(t,
		"taken_at >= TIMESTAMP('2026-12-31 00:00:00+09:00') AND taken_at < TIMESTAMP('2027-01-01 00:00:00+09:00')",
		yesterdayCondition("taken_at", first))
	assert.Equal(t,
		"taken_at >= TIMESTAMP('2027-01-01 00:00:00+09:00') AND taken_at < TIMESTAMP('2027-01-02 00:00:00+09:00')",
		yesterdayCondition("taken_at", first.AddDate(0, 0, 1)))
}
