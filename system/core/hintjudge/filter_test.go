package hintjudge

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestClassify_SendsOnlyOrdinaryMessages(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string // 送るときは本文、送らないときは空
	}{
		{"ordinary_japanese", "どうやって参加するの？", "どうやって参加するの？"},
		{"ordinary_english", "How do I get a seat?", "How do I get a seat?"},
		{"surrounding_spaces_are_trimmed", "  参加したいです  ", "参加したいです"},
		{"exactly_200_runes", strings.Repeat("あ", 200), strings.Repeat("あ", 200)},
		{"short_digits_are_allowed", "117番に座りたい", "117番に座りたい"},
		{"a_few_separated_numbers_are_allowed", "in 117 for 30 min", "in 117 for 30 min"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cleaned, reason := classify(Message{Text: tt.text})
			assert.Empty(t, reason)
			assert.Equal(t, tt.want, cleaned)
		})
	}
}

func TestClassify_NeverSends(t *testing.T) {
	tests := []struct {
		name               string
		text               string
		isModeratorOrOwner bool
		isBot              bool
		guidedByRule       bool
		want               SkipReason
	}{
		{name: "half_width_bang", text: "!in", want: SkipCommandPrefix},
		{name: "full_width_bang", text: "！in", want: SkipCommandPrefix},
		{name: "slash", text: "/in", want: SkipCommandPrefix},
		{name: "full_width_slash", text: "／in", want: SkipCommandPrefix},
		{name: "prefix_after_leading_spaces", text: "  !in", want: SkipCommandPrefix},
		{name: "guided_by_rule", text: "iseat", guidedByRule: true, want: SkipRuleHint},
		{name: "moderator_or_owner", text: "どうやって参加するの？", isModeratorOrOwner: true, want: SkipModeratorOrOwner},
		{name: "bot_itself", text: "どうやって参加するの？", isBot: true, want: SkipBot},
		{name: "empty", text: "", want: SkipEmpty},
		{name: "spaces_only", text: " 　 ", want: SkipEmpty},
		{name: "emoji_only", text: "🙂🙂", want: SkipEmpty},
		{name: "bang_then_symbols", text: "!?…", want: SkipCommandPrefix},
		{name: "punctuation_only", text: "？？？", want: SkipEmpty},
		{name: "201_runes", text: strings.Repeat("あ", 201), want: SkipTooLong},
		{name: "url_with_scheme", text: "ここ見て https://example.com/path", want: SkipSensitive},
		{name: "url_without_scheme", text: "example.com を見てね", want: SkipSensitive},
		{name: "url_www", text: "www.example を見てね", want: SkipSensitive},
		{name: "short_url", text: "youtu.be/abc", want: SkipSensitive},
		{name: "email", text: "連絡は taro.sample@example.org まで", want: SkipSensitive},
		{name: "at_mention", text: "@someone こんにちは", want: SkipSensitive},
		{name: "full_width_at_mention", text: "＠someone こんにちは", want: SkipSensitive},
		{name: "phone_hyphenated", text: "090-1234-5678 にかけて", want: SkipSensitive},
		{name: "phone_plain", text: "09012345678", want: SkipSensitive},
		{name: "phone_full_width_digits", text: "０９０１２３４５６７８", want: SkipSensitive},
		{name: "phone_with_spaces", text: "電話は 090 1234 5678 です", want: SkipSensitive},
		{name: "seven_digits_exactly", text: "1234567", want: SkipSensitive},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cleaned, reason := classify(Message{Text: tt.text, IsModeratorOrOwner: tt.isModeratorOrOwner, IsBot: tt.isBot, GuidedByRule: tt.guidedByRule})
			assert.Equal(t, tt.want, reason)
			assert.Empty(t, cleaned)
		})
	}
}

func TestHasLongDigitRun(t *testing.T) {
	assert.False(t, hasLongDigitRun("123456"), "6 digits")
	assert.True(t, hasLongDigitRun("1234567"), "7 digits")
	assert.False(t, hasLongDigitRun("117 abc 4567"), "a word breaks the run")
	assert.False(t, hasLongDigitRun("123  456  789"), "two separators in a row break the run")
	assert.False(t, hasLongDigitRun("12-34-56"), "6 digits across separators")
	assert.True(t, hasLongDigitRun("12-34-56-78"), "8 digits across separators")
}
