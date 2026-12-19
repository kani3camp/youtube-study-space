package openaiapi

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// longDigitRunDigits は、これ以上の桁が連なる数字の並びを電話番号などとみなして送らない桁数。
const longDigitRunDigits = 7

// schemePattern は、スキームのある URL（`https://`）。ドメインのないもの（`mailto:` を除く `xxx://`）も拾う。
var schemePattern = regexp.MustCompile(`(?i)[a-z][a-z0-9+.\-]*://`)

// ContainsSensitiveText は、URL・ドメイン名・メールアドレス・`@`・長い数字の並びを含む文かを返す。
// 含む文は、個人に結び付く情報の可能性があるため外部へ送らない。
//
// 調べる前に NFKC でそろえる。全角の英数字・記号（`．`・`＠`）や、見た目の似た文字（`․` U+2024・`﹒` U+FE52・`｡` U+FF61）を、
// 呼び出し元（時間の読み取り・案内の判定）が正規化しているかによらず、同じ文字として扱うため。
func ContainsSensitiveText(text string) bool {
	normalized := norm.NFKC.String(text)
	return strings.Contains(normalized, "@") || schemePattern.MatchString(normalized) ||
		hasJoinedLabelSeparator(normalized) || hasLongDigitRun(normalized)
}

// hasJoinedLabelSeparator は、ドメイン名の区切りになる文字の両側に、空白以外の文字がある文かを返す。
// 区切りは IDNA が認める4種（`.`・`。`・`．`・`｡`）で、NFKC でそろえた後は `.` と `。` の2種になる。
//
// ドメインかどうかは見分けない。トップレベルドメインの一覧にない名前（`nas.local`）、一覧より新しいトップレベルドメイン、
// 助詞やハイフンを続けて書いたもの（`例え.みんなの資料`・`example.com-資料`）、国際化ドメインの多様な文字など、
// 見分けようとすると取りこぼしが残るため。送らなければ AI を使わないだけで利用者に害はないので、
// ふつうの文（`英語の長文。数学も`）も送らない側に倒す。
// 例外は、区切りが1個だけの小数（`1.5h`・`3.5時間`）だけとする。数字が区切りをはさんで続くもの（`10.0.0.1`・`1.2.3`）は、
// IP アドレスや番号の可能性があるため例外にしない。
func hasJoinedLabelSeparator(text string) bool {
	runes := []rune(text)
	for i := range runes {
		if isJoinedSeparator(runes, i) && !isDecimalPoint(runes, i) {
			return true
		}
	}
	return false
}

// isJoinedSeparator は、runes[i] が区切りの文字で、両側に空白以外の文字があるかを返す。
func isJoinedSeparator(runes []rune, i int) bool {
	if i <= 0 || i+1 >= len(runes) || (runes[i] != '.' && runes[i] != '\u3002') {
		return false
	}
	return !unicode.IsSpace(runes[i-1]) && !unicode.IsSpace(runes[i+1])
}

// isDecimalPoint は、runes[i] の区切りが、区切り1個だけの小数の小数点かを返す。
// 左右の数字の並びの外側に、両側に文字がある別の区切りが続くとき（`10.0.0.1`・`1.5.3`）は小数とみなさない。
// 文末の句点（`3.5.`）のように、外側の区切りの片側が空白か文の端なら、小数とみなす。
func isDecimalPoint(runes []rune, i int) bool {
	if !isASCIIDigit(runes[i-1]) || !isASCIIDigit(runes[i+1]) {
		return false
	}
	start := i - 1
	for start > 0 && isASCIIDigit(runes[start-1]) {
		start--
	}
	end := i + 1
	for end+1 < len(runes) && isASCIIDigit(runes[end+1]) {
		end++
	}
	return !isJoinedSeparator(runes, start-1) && !isJoinedSeparator(runes, end+1)
}

// isASCIIDigit は、半角の数字かを返す。全角の数字は NFKC で半角にそろえてある。
func isASCIIDigit(r rune) bool {
	return r >= '0' && r <= '9'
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
