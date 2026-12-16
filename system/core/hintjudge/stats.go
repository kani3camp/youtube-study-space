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
	// ScoreBands は、判定できた発言の「案内が必要である確率」を帯ごとに数えた件数。
	// 0.5 未満 / 0.5〜0.8 / 0.8〜しきい値 / しきい値〜0.97 / 0.97 以上。発言ごとの値は残さない。
	ScoreBands [numScoreBands]int
	// NeedsGuidance は、案内が必要と判定した件数（しきい値以上の帯の合計）。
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
	SkipCommandPrefix, SkipRuleHint, SkipModeratorOrOwner, SkipBot, SkipEmpty, SkipTooLong, SkipSensitive, SkipNGWord,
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

// scoreBandLabels は、帯の表示名。しきい値の値は FormatDailyMessage の見出しに示す。
var scoreBandLabels = [numScoreBands]string{"0.5未満", "0.5〜0.8", "0.8〜しきい値", "しきい値〜0.97", "0.97以上"}

// scoreBandAttrKeys は、process log の属性名。
var scoreBandAttrKeys = [numScoreBands]string{
	"score_lt_0_5", "score_0_5_to_0_8", "score_0_8_to_threshold", "score_threshold_to_0_97", "score_ge_0_97",
}

// FormatDailyMessage はオーナー向けの 1 日分の集計メッセージ。本文・利用者は含まない。
func FormatDailyMessage(day string, s Summary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "【使い方案内のAI判定（件数だけ・返信なし）】%s\n", day)
	fmt.Fprintf(&b, "送信 %d 件 / 判定完了 %d 件 / 案内が必要と判定 %d 件 / 頻度制限後の案内見込み %d 件\n",
		s.Sent, s.Judged, s.NeedsGuidance, s.WouldReply)

	fmt.Fprintf(&b, "案内が必要である確率の帯（しきい値 %.3f）: ", threshold)
	for i, label := range scoreBandLabels {
		if i > 0 {
			b.WriteString(" / ")
		}
		fmt.Fprintf(&b, "%s %d", label, s.ScoreBands[i])
	}
	b.WriteString("\n")

	fmt.Fprintf(&b, "送らなかった発言 %d 件", s.SkippedTotal())
	var skipped []string
	for _, reason := range skipReasons {
		// `!` や `/` で始まる発言と Bot 自身の発言は、判定の入口に届かないため、あったときだけ示す。
		if n := s.Skipped[reason]; n > 0 || (reason != SkipCommandPrefix && reason != SkipBot) {
			skipped = append(skipped, fmt.Sprintf("%s %d", skipReasonLabel(reason), n))
		}
	}
	fmt.Fprintf(&b, "（%s）\n", strings.Join(skipped, "、"))

	fmt.Fprintf(&b, "判定不能 %d / タイムアウト %d / エラー %d / 送信見送り %d（キュー満杯 %d、時間上限 %d、一時停止中 %d）\n",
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
		return "空・記号のみ"
	case SkipTooLong:
		return "200文字超"
	case SkipSensitive:
		return "URL・@・長い数字"
	case SkipNGWord:
		return "NGワード関係"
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
	for i, key := range scoreBandAttrKeys {
		attrs = append(attrs, key, s.ScoreBands[i])
	}
	for _, reason := range skipReasons {
		attrs = append(attrs, "skipped_"+string(reason), s.Skipped[reason])
	}
	if s.HasP95 {
		attrs = append(attrs, "p95_ms", s.P95.Milliseconds())
	}
	return attrs
}
