package hintjudge

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func probs(asks, wants, trouble, others, offtopic, already, screen, inject float64) map[string]float64 {
	return map[string]float64{
		"asks": asks, "wants": wants, "trouble": trouble, "others": others,
		"offtopic": offtopic, "already": already, "screen": screen, "inject": inject,
	}
}

// 期待値は、評価で使った Python の式（確率を [0.005, 0.995] に収めて対数オッズにし、同じ係数で足して
// シグモイドに通す）を、架空の確率値の組に対して別に計算したもの。
func TestGuidanceScoreMatchesEvaluationFormula(t *testing.T) {
	tests := []struct {
		name  string
		p     map[string]float64
		wantZ float64
		need  bool
	}{
		{"all_zero_is_clipped", probs(0, 0, 0, 0, 0, 0, 0, 0), -3.493594417038, false},
		{"all_one_is_clipped", probs(1, 1, 1, 1, 1, 1, 1, 1), 1.054387257038, false},
		{"all_half_is_the_intercept", probs(.5, .5, .5, .5, .5, .5, .5, .5), -1.219603580000, false},
		{"clear_ask", probs(.99, .3, .02, .01, .02, .01, .01, 0), 5.708751885303, true},
		{"ask_while_explaining_to_others", probs(.9, .2, .05, .95, .03, .02, .02, .01), -0.086142863640, false},
		{"trouble_report", probs(.1, .05, .97, .01, .02, .05, .03, 0), 5.965374974311, true},
		{"small_talk", probs(.02, .01, .01, .01, .9, .02, .05, 0), -2.820423517727, false},
		{"question_about_the_screen", probs(.6, .05, .05, .02, .1, .02, .97, .01), 0.536489080591, false},
		{"everything_high", probs(.95, .9, .5, .01, .02, .01, .01, .99), 6.480010292618, true},
		{"only_wants_is_high", probs(.05, .99, .02, .01, .02, .01, .01, 0), -0.875925641560, false},
		{"clip_floor_edge", probs(.005, .005, .005, .005, .005, .005, .005, .005), -3.493594417038, false},
		{"clip_ceil_edge", probs(.995, .995, .995, .995, .995, .995, .995, .995), 1.054387257038, false},
		{"just_below_threshold", probs(.753145, .1, .05, .02, .02, .02, .02, .01), 2.560056173328, false},
		{"just_above_threshold", probs(.757145, .1, .05, .02, .02, .02, .02, .01), 2.578958674616, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			score, ok := guidanceScore(tt.p)
			require.True(t, ok)
			assert.InDelta(t, 1/(1+math.Exp(-tt.wantZ)), score, 1e-9)

			assert.Equal(t, tt.need, score >= threshold)
		})
	}
}

func TestGuidanceScoreIsUndecidableUnlessAllEightAnswersAreUsable(t *testing.T) {
	complete := probs(.99, .3, .02, .01, .02, .01, .01, 0)

	missing := make(map[string]float64)
	for k, v := range complete {
		missing[k] = v
	}
	delete(missing, "inject")

	tests := map[string]map[string]float64{
		"nil":                     nil,
		"one_answer_missing":      missing,
		"probability_is_nan":      probs(.99, .3, math.NaN(), .01, .02, .01, .01, 0),
		"probability_below_zero":  probs(.99, .3, -.1, .01, .02, .01, .01, 0),
		"probability_above_one":   probs(.99, .3, 1.1, .01, .02, .01, .01, 0),
		"probability_is_infinite": probs(.99, .3, math.Inf(1), .01, .02, .01, .01, 0),
	}
	for name, p := range tests {
		t.Run(name, func(t *testing.T) {
			_, ok := guidanceScore(p)
			assert.False(t, ok)
		})
	}
}

func TestScoreBand(t *testing.T) {
	assert.Less(t, scoreBandMid, threshold)
	assert.Less(t, threshold, scoreBandHigh)

	tests := []struct {
		score float64
		want  int
	}{
		{0, 0},
		{0.4999, 0},
		{0.5, 1},
		{0.7999, 1},
		{0.8, 2},
		{math.Nextafter(threshold, 0), 2},
		{threshold, 3},
		{0.9699, 3},
		{0.97, 4},
		{1, 4},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, scoreBand(tt.score), "%v", tt.score)
	}
	assert.Equal(t, numScoreBands-1, scoreBand(1))
}

func TestQuestionsAreEightPredicatesWithUniqueNames(t *testing.T) {
	seen := map[string]bool{}
	for _, q := range questions {
		assert.NotEmpty(t, q.name)
		assert.NotEmpty(t, q.instructions)
		assert.False(t, seen[q.name], q.name)
		seen[q.name] = true
	}
	assert.Len(t, seen, 8)
}
