package hintjudge

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPercentile95(t *testing.T) {
	_, ok := percentile95(nil)
	assert.False(t, ok)

	samples := make([]time.Duration, 0, 100)
	for i := 100; i >= 1; i-- { // 順不同で与えても並べ替えて数える
		samples = append(samples, time.Duration(i)*time.Millisecond)
	}
	got, ok := percentile95(samples)
	require.True(t, ok)
	assert.Equal(t, 95*time.Millisecond, got)

	got, ok = percentile95([]time.Duration{287 * time.Millisecond})
	require.True(t, ok)
	assert.Equal(t, 287*time.Millisecond, got)
}

func TestAccumulatorTakeResets(t *testing.T) {
	var a accumulator
	a.update(func(c *Counts) { c.Sent = 3; c.Skipped[SkipTooLong] = 2 })
	a.addLatency(10 * time.Millisecond)

	first := a.take()
	assert.Equal(t, 3, first.Sent)
	assert.Equal(t, 2, first.Skipped[SkipTooLong])
	assert.True(t, first.HasP95)

	second := a.take()
	assert.Zero(t, second.Sent)
	assert.Zero(t, second.SkippedTotal())
	assert.False(t, second.HasP95)
}

func TestFormatDailyMessage(t *testing.T) {
	summary := Summary{
		Counts: Counts{
			Sent: 123, Judged: 118, NeedsGuidance: 7, WouldReply: 3,
			Undecidable: 2, TimedOut: 1, Errored: 2,
			DroppedQueueFull: 4, DroppedOverLimit: 5, DroppedPaused: 6,
			Skipped: map[SkipReason]int{SkipCommandPrefix: 10, SkipRuleHint: 1, SkipSensitive: 2},
		},
		P95: 287 * time.Millisecond, HasP95: true,
	}
	assert.Equal(t, "【案内の判定（件数だけ数える試験・返信なし）】2026-12-16\n"+
		"判定のため送信 123 件 → 案内が必要と判定 7 件（頻度の制限を通して案内したはずの件数 3 件）\n"+
		"送らなかった発言 13 件（!や/で始まる 10、ルールで案内 1、モデレーター・オーナー 0、Bot 0、空・記号だけ 0、長すぎる 0、URL・@・長い数字 2）\n"+
		"判定できず 2 / 打ち切り 1 / エラー 2 / 捨てた 15（待ち行列 4、上限 5、停止中 6）\n"+
		"応答時間 p95 287 ms", FormatDailyMessage("2026-12-16", summary))
}

func TestFormatDailyMessage_ZeroDayIsStillReported(t *testing.T) {
	message := FormatDailyMessage("2026-12-17", Summary{Counts: Counts{Skipped: map[SkipReason]int{}}})
	assert.Contains(t, message, "判定のため送信 0 件 → 案内が必要と判定 0 件")
	assert.Contains(t, message, "応答時間 p95 -")
}
