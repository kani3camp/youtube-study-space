package hintjudge

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

// maxLatencySamples は、1 つの集計期間で p95 の計算に使う応答時間の最大件数。
// 1 時間あたりの呼び出し上限より十分大きく、超えた分は p95 に含めない。
const maxLatencySamples = 20000

// Counts は集計期間中の件数。発言の本文・発言ごとの結果・利用者は含まない。
type Counts struct {
	// Sent は Decisions API へ送った件数。
	Sent int
	// Judged は、8 つの答えが揃って案内の要否を判定できた件数。
	Judged int
	// NeedsGuidance は、案内が必要と判定した件数。
	NeedsGuidance int
	// WouldReply は、案内が必要と判定した発言のうち、頻度の制限を通して実際に案内したはずの件数。
	WouldReply int
	// Undecidable は、応答は受け取れたが、答えが揃わず判定できなかった件数。
	Undecidable int
	// TimedOut は、打ち切った（時間切れ）件数。
	TimedOut int
	// Errored は、HTTP エラー・通信エラー・不正な応答などで失敗した件数（時間切れを除く）。
	Errored int

	// DroppedQueueFull は、待ち行列が満杯で捨てた件数。
	DroppedQueueFull int
	// DroppedOverLimit は、1 時間あたりの呼び出し上限に達して送らなかった件数。
	DroppedOverLimit int
	// DroppedPaused は、連続失敗による停止中で送らなかった件数。
	DroppedPaused int

	// Skipped は、外部へ送らなかった発言の件数（理由別）。
	Skipped map[SkipReason]int
}

// Summary は集計期間の結果。
type Summary struct {
	Counts
	// P95 は、応答を受け取れた呼び出しの応答時間の 95 パーセンタイル。HasP95 が false のときは意味を持たない。
	P95    time.Duration
	HasP95 bool
}

// skipReasons は、集計で表示する順序。
var skipReasons = [...]SkipReason{
	SkipCommandPrefix, SkipRuleHint, SkipModeratorOrOwner, SkipBot, SkipEmpty, SkipTooLong, SkipSensitive,
}

// SkippedTotal は、外部へ送らなかった発言の合計。
func (c Counts) SkippedTotal() int {
	total := 0
	for _, n := range c.Skipped {
		total += n
	}
	return total
}

// accumulator は 1 つの集計期間の件数と応答時間を持つ。
type accumulator struct {
	mu        sync.Mutex
	counts    Counts
	latencies []time.Duration
}

func (a *accumulator) update(f func(*Counts)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.counts.Skipped == nil {
		a.counts.Skipped = make(map[SkipReason]int)
	}
	f(&a.counts)
}

func (a *accumulator) addLatency(d time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.latencies) < maxLatencySamples {
		a.latencies = append(a.latencies, d)
	}
}

// take は現在の集計を返し、次の期間のために空に戻す。
func (a *accumulator) take() Summary {
	a.mu.Lock()
	defer a.mu.Unlock()
	summary := Summary{Counts: a.counts}
	if summary.Skipped == nil {
		summary.Skipped = make(map[SkipReason]int)
	}
	summary.P95, summary.HasP95 = percentile95(a.latencies)
	a.counts = Counts{}
	a.latencies = nil
	return summary
}

// percentile95 は nearest-rank 法による 95 パーセンタイル。
func percentile95(samples []time.Duration) (time.Duration, bool) {
	if len(samples) == 0 {
		return 0, false
	}
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	rank := int(math.Ceil(0.95*float64(len(sorted)))) - 1
	return sorted[rank], true
}

// FormatDailyMessage はオーナー向けの 1 日分の集計メッセージ。本文・利用者は含まない。
func FormatDailyMessage(day string, s Summary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "【案内の判定（件数だけ数える試験・返信なし）】%s\n", day)
	fmt.Fprintf(&b, "判定のため送信 %d 件 → 案内が必要と判定 %d 件（頻度の制限を通して案内したはずの件数 %d 件）\n",
		s.Sent, s.NeedsGuidance, s.WouldReply)
	fmt.Fprintf(&b, "送らなかった発言 %d 件（", s.SkippedTotal())
	for i, reason := range skipReasons {
		if i > 0 {
			b.WriteString("、")
		}
		fmt.Fprintf(&b, "%s %d", skipReasonLabel(reason), s.Skipped[reason])
	}
	b.WriteString("）\n")
	fmt.Fprintf(&b, "判定できず %d / 打ち切り %d / エラー %d / 捨てた %d（待ち行列 %d、上限 %d、停止中 %d）\n",
		s.Undecidable, s.TimedOut, s.Errored,
		s.DroppedQueueFull+s.DroppedOverLimit+s.DroppedPaused, s.DroppedQueueFull, s.DroppedOverLimit, s.DroppedPaused)
	if s.HasP95 {
		fmt.Fprintf(&b, "応答時間 p95 %d ms", s.P95.Milliseconds())
	} else {
		b.WriteString("応答時間 p95 -")
	}
	return b.String()
}

func skipReasonLabel(reason SkipReason) string {
	switch reason {
	case SkipCommandPrefix:
		return "!や/で始まる"
	case SkipRuleHint:
		return "ルールで案内"
	case SkipModeratorOrOwner:
		return "モデレーター・オーナー"
	case SkipBot:
		return "Bot"
	case SkipEmpty:
		return "空・記号だけ"
	case SkipTooLong:
		return "長すぎる"
	case SkipSensitive:
		return "URL・@・長い数字"
	default:
		return string(reason)
	}
}

// logAttrs は、1 時間ごとの process log に出す属性。件数と応答時間だけを含む。
func (s Summary) logAttrs() []any {
	attrs := []any{
		"sent", s.Sent,
		"judged", s.Judged,
		"needs_guidance", s.NeedsGuidance,
		"would_reply", s.WouldReply,
		"undecidable", s.Undecidable,
		"timed_out", s.TimedOut,
		"errored", s.Errored,
		"dropped_queue_full", s.DroppedQueueFull,
		"dropped_over_limit", s.DroppedOverLimit,
		"dropped_paused", s.DroppedPaused,
	}
	for _, reason := range skipReasons {
		attrs = append(attrs, "skipped_"+string(reason), s.Skipped[reason])
	}
	if s.HasP95 {
		attrs = append(attrs, "p95_ms", s.P95.Milliseconds())
	}
	return attrs
}
