package hintjudge

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"app.modules/core/openaiapi"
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

// maxMessageRunes は、外部へ送る本文の最大文字数。前後の空白を除く前の長さで数える。
const maxMessageRunes = 200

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
	switch {
	case hasCommandPrefix(text):
		return "", SkipCommandPrefix
	case !hasLetterOrNumber(keycapPattern.ReplaceAllString(text, "")):
		return "", SkipEmpty
	case utf8.RuneCountInString(msg.Text) > maxMessageRunes:
		return "", SkipTooLong
	case openaiapi.ContainsSensitiveText(text):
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
