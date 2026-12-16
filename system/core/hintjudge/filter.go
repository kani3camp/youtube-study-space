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
	// SkipNGWord は、NG ワードの確認が正常に終わらなかった発言、またはモデレーターへの通知だけの NG ワードに一致した発言。
	// ブロックした発言は、判定の入口に届かないため数えない。
	SkipNGWord SkipReason = "ng_word"
	// SkipRuleHint は、ルール（utils.DetectMissingPrefixHint）で案内できる発言（Message.GuidedByRule）。
	SkipRuleHint SkipReason = "rule_hint"
)

const (
	// maxMessageRunes は、外部へ送る本文の最大文字数。前後の空白を除く前の長さで数える。
	maxMessageRunes = 200
	// longDigitRunDigits は、これ以上の桁が連なる数字の並びを電話番号などとみなして送らない桁数。
	longDigitRunDigits = 7
)

// urlPattern は URL らしい文字列。スキームのあるもの、または「文字か数字.英字2文字以上」の形（ドメイン名らしいもの。
// `例え.jp` のような日本語のドメインを含む）を、トップレベルドメインを限らずに広く拾う。
// `.` の代わりに句点（`forms。gle`）を打ったものは、ふつうの文の区切りと見分けるため、直前が英数字のときだけ拾う。過剰に拾っても送らないだけなので、見逃しを避ける向きに広く取る。
// 全角の文字は、あらかじめ foldFullWidth で半角にそろえてから使う。
var urlPattern = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.\-]*://|[\p{L}\p{N}][\p{L}\p{N}\-]*\.[a-z]{2,}|[a-z0-9][。｡][a-z]{2,})`)

// keycapPattern は、`1️⃣` のような囲み数字（数字・#・* ＋ 異体字選択子 ＋ U+20E3）。絵文字として扱う。
var keycapPattern = regexp.MustCompile(`[0-9#*]\x{FE0F}?\x{20E3}`)

// classify は発言を外部へ送ってよいか判断する。送ってよいときは、前後の空白を除いた本文を返す。
// 送らないときは、その理由を返す。
func classify(msg Message) (cleaned string, reason SkipReason) {
	switch {
	case msg.IsBot:
		return "", SkipBot
	case msg.IsModeratorOrOwner:
		return "", SkipModeratorOrOwner
	case msg.NGWordUnchecked:
		return "", SkipNGWord
	}

	text := strings.TrimSpace(msg.Text)
	folded := foldFullWidth(text)
	switch {
	case hasCommandPrefix(text):
		return "", SkipCommandPrefix
	case !hasLetterOrNumber(keycapPattern.ReplaceAllString(text, "")):
		return "", SkipEmpty
	case utf8.RuneCountInString(msg.Text) > maxMessageRunes:
		return "", SkipTooLong
	case isSensitive(folded):
		return "", SkipSensitive
	case msg.GuidedByRule:
		return "", SkipRuleHint
	}
	return text, ""
}

// foldFullWidth は、全角の ASCII 記号・英数字と全角スペースを半角にそろえる。
func foldFullWidth(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '\uff01' && r <= '\uff5e':
			return r - 0xfee0
		case r == '\u3000':
			return ' '
		}
		return r
	}, s)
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

// isSensitive は、全角を半角にそろえた本文に、URL・メールアドレス・`@`・長い数字の並びがあるかを返す。
func isSensitive(folded string) bool {
	return strings.Contains(folded, "@") || urlPattern.MatchString(folded) || hasLongDigitRun(folded)
}

// hasLongDigitRun は、longDigitRunDigits 桁以上の数字が、間に文字をはさまずに連なっているかを返す。
// 空白や記号は、種類も個数も問わず、並びを途切れさせない（電話番号の区切りには多くの書き方があるため）。
func hasLongDigitRun(text string) bool {
	digits := 0
	for _, r := range text {
		switch {
		case unicode.IsDigit(r):
			digits++
			if digits >= longDigitRunDigits {
				return true
			}
		case unicode.IsLetter(r) && !unicode.Is(unicode.Lm, r):
			// 長音（ー・ｰ）などの修飾文字（Lm）は、ハイフンの代わりに打たれることがあるため、文字とみなさない。
			digits = 0
		}
	}
	return false
}
