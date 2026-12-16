package hintjudge

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"app.modules/core/utils"
)

// SkipReason は、発言を外部へ送らなかった理由。集計の区分としてだけ使う。
type SkipReason string

const (
	// SkipModeratorOrOwner はモデレーター・オーナーの発言。
	SkipModeratorOrOwner SkipReason = "moderator_or_owner"
	// SkipBot は Bot 自身の発言。
	SkipBot SkipReason = "bot"
	// SkipCommandPrefix は `!` `！` `/` `／` で始まる発言。Bot がコマンドとして処理する。
	SkipCommandPrefix SkipReason = "command_prefix"
	// SkipEmpty は空、または文字も数字もない（絵文字・記号だけの）発言。
	SkipEmpty SkipReason = "empty_or_symbol"
	// SkipTooLong は maxMessageRunes を超える発言。
	SkipTooLong SkipReason = "too_long"
	// SkipSensitive は URL・メールアドレス・`@` の付いた言及・長い数字の並びを含む発言。
	SkipSensitive SkipReason = "sensitive"
	// SkipRuleHint は、ルール（utils.DetectMissingPrefixHint）で案内できる発言（Message.GuidedByRule）。
	SkipRuleHint SkipReason = "rule_hint"
)

const (
	// maxMessageRunes は、外部へ送る本文の最大文字数。
	maxMessageRunes = 200
	// longDigitRunDigits は、これ以上の桁が連なる数字の並びを電話番号などとみなして送らない桁数。
	longDigitRunDigits = 7
)

// urlPattern は URL らしい文字列。スキーム、`www.`、代表的なトップレベルドメインで終わるホスト名を拾う。
// 過剰に拾っても送らないだけなので、見逃しを避ける向きに広く取る。
var urlPattern = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.\-]*://|：／／|\bwww\.|\b[a-z0-9\-]+(?:\.[a-z0-9\-]+)*\.(?:com|net|org|jp|io|co|me|tv|be|gg|ly|app|dev|info|biz|xyz|kr|cn|tw|uk|us|ru|de|fr)\b)`)

// digitSeparators は、数字の並びを途切れさせずにつなぐ区切り文字（電話番号の `-` や空白など）。
const digitSeparators = " -‐‑‒–—―ー－−()（）.．,，、+＋"

// classify は発言を外部へ送ってよいか判断する。送ってよいときは、前後の空白を除いた本文を返す。
// 送らないときは、その理由を返す。
func classify(msg Message) (cleaned string, reason SkipReason) {
	switch {
	case msg.IsBot:
		return "", SkipBot
	case msg.IsModeratorOrOwner:
		return "", SkipModeratorOrOwner
	}

	text := strings.TrimSpace(msg.Text)
	switch {
	case hasCommandPrefix(text):
		return "", SkipCommandPrefix
	case !hasLetterOrNumber(text):
		return "", SkipEmpty
	case utf8.RuneCountInString(text) > maxMessageRunes:
		return "", SkipTooLong
	case isSensitive(text):
		return "", SkipSensitive
	case msg.GuidedByRule:
		return "", SkipRuleHint
	}
	return text, ""
}

func hasCommandPrefix(text string) bool {
	return strings.HasPrefix(text, utils.CommandPrefix) ||
		strings.HasPrefix(text, utils.CommandPrefixFullWidth) ||
		strings.HasPrefix(text, utils.MemberCommandPrefix) ||
		strings.HasPrefix(text, utils.MemberCommandPrefixFullWidth)
}

func hasLetterOrNumber(text string) bool {
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return true
		}
	}
	return false
}

func isSensitive(text string) bool {
	return strings.ContainsAny(text, "@＠") || urlPattern.MatchString(text) || hasLongDigitRun(text)
}

// hasLongDigitRun は、longDigitRunDigits 桁以上の数字が（区切り文字を1つ挟んでも）連なっているかを返す。
func hasLongDigitRun(text string) bool {
	digits := 0
	previousSeparator := false
	for _, r := range text {
		switch {
		case unicode.IsDigit(r):
			digits++
			previousSeparator = false
			if digits >= longDigitRunDigits {
				return true
			}
		case strings.ContainsRune(digitSeparators, r) && digits > 0 && !previousSeparator:
			previousSeparator = true
		default:
			digits = 0
			previousSeparator = false
		}
	}
	return false
}
