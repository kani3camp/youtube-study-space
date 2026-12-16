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
			ScoreBands:  [numScoreBands]int{90, 10, 8, 4, 6},
			Undecidable: 2, TimedOut: 1, Errored: 2,
			DroppedQueueFull: 4, DroppedOverLimit: 5, DroppedPaused: 6,
			Skipped: map[SkipReason]int{SkipRuleHint: 1, SkipSensitive: 2, SkipNGWord: 3},
		},
		P95: 287 * time.Millisecond, HasP95: true,
	}
	assert.Equal(t, "【使い方案内のAI判定（件数だけ・返信なし）】2026-12-16\n"+
		"送信 123 件 / 判定完了 118 件 / 案内が必要と判定 7 件 / 頻度制限後の案内見込み 3 件\n"+
		"案内が必要である確率の帯（しきい値 0.929）: 0.5未満 90 / 0.5〜0.8 10 / 0.8〜しきい値 8 / しきい値〜0.97 4 / 0.97以上 6\n"+
		"送らなかった発言 6 件（ルールで案内 1、モデレーター・オーナー 0、空・記号のみ 0、200文字超 0、URL・@・長い数字 2、NGワード関係 3）\n"+
		"判定不能 2 / タイムアウト 1 / エラー 2 / 送信見送り 15（キュー満杯 4、時間上限 5、一時停止中 6）\n"+
		"応答時間 p95 287 ms", FormatDailyMessage("2026-12-16", summary))
}

func TestFormatDailyMessage_ShowsEntranceOnlyReasonsOnlyWhenTheyHappened(t *testing.T) {
	summary := Summary{Counts: Counts{Skipped: map[SkipReason]int{SkipCommandPrefix: 4, SkipBot: 1}}}
	message := FormatDailyMessage("2026-12-16", summary)
	assert.Contains(t, message, "送らなかった発言 5 件（!や/で始まる 4、ルールで案内 0")
	assert.Contains(t, message, "Bot 1")

	zero := FormatDailyMessage("2026-12-16", Summary{Counts: Counts{Skipped: map[SkipReason]int{}}})
	assert.NotContains(t, zero, "!や/で始まる")
	assert.NotContains(t, zero, "Bot")
}

func TestFormatDailyMessage_ZeroDayIsStillReported(t *testing.T) {
	message := FormatDailyMessage("2026-12-17", Summary{Counts: Counts{Skipped: map[SkipReason]int{}}})
	assert.Contains(t, message, "送信 0 件 / 判定完了 0 件 / 案内が必要と判定 0 件")
	assert.Contains(t, message, "応答時間 p95 -")
}
