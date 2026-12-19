package openaiapi

import (
	"regexp"
	"strings"
	"unicode"
)

// longDigitRunDigits は、これ以上の桁が連なる数字の並びを電話番号などとみなして送らない桁数。
const longDigitRunDigits = 7

// schemePattern は、スキームのある URL（`https://`）。ドメインのないもの（`mailto:` を除く `xxx://`）も拾う。
var schemePattern = regexp.MustCompile(`(?i)[a-z][a-z0-9+.\-]*://`)

// ContainsSensitiveText は、URL・ドメイン名・メールアドレス・`@`・長い数字の並びを含む文かを返す。全角の文字は半角とみなして調べる。
// 含む文は、個人に結び付く情報の可能性があるため外部へ送らない。
func ContainsSensitiveText(text string) bool {
	folded := foldFullWidth(text)
	return strings.Contains(folded, "@") || schemePattern.MatchString(folded) || hasJoinedLabelSeparator(folded) || hasLongDigitRun(folded)
}

// hasJoinedLabelSeparator は、ドメイン名の区切りになる文字（`.`・`。`・`．`・`｡`）の両側に、空白以外の文字がある文かを返す。
// `．` は foldFullWidth で `.` にそろえてから調べる。
//
// ドメインかどうかは見分けない。トップレベルドメインの一覧にない名前（`nas.local`）、一覧より新しいトップレベルドメイン、
// 助詞やハイフンを続けて書いたもの（`例え.みんなの資料`・`example.com-資料`）、国際化ドメインの多様な文字など、
// 見分けようとすると取りこぼしが残るため。送らなければ AI を使わないだけで利用者に害はないので、
// ふつうの文（`英語の長文。数学も`）も送らない側に倒す。
// 例外は、左右がどちらも数字の小数（`1.5h`・`3.5時間`）だけとする。
func hasJoinedLabelSeparator(text string) bool {
	runes := []rune(text)
	for i := 1; i+1 < len(runes); i++ {
		if !isLabelSeparator(runes[i]) {
			continue
		}
		left, right := runes[i-1], runes[i+1]
		if unicode.IsSpace(left) || unicode.IsSpace(right) {
			continue
		}
		if isASCIIDigit(left) && isASCIIDigit(right) {
			continue
		}
		return true
	}
	return false
}

// isLabelSeparator は、IDNA がドメイン名のラベルの区切りとして認める文字かを返す。
func isLabelSeparator(r rune) bool {
	return r == '.' || r == '\u3002' || r == '\uff0e' || r == '\uff61'
}

// isASCIIDigit は、半角の数字かを返す。全角の数字は foldFullWidth で半角にそろえてある。
func isASCIIDigit(r rune) bool {
	return r >= '0' && r <= '9'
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
