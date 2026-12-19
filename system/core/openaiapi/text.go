package openaiapi

import (
	"regexp"
	"strings"
	"unicode"
)

// longDigitRunDigits は、これ以上の桁が連なる数字の並びを電話番号などとみなして送らない桁数。
const longDigitRunDigits = 7

// urlPattern は URL らしい文字列。過剰に拾っても送らないだけなので、見逃しを避ける向きに広く取る。拾うのは次の形。
//   - スキームのあるもの（`https://`）。
//   - 文字か数字に `.` と2文字以上の文字が続くもの（ドメイン名らしいもの）。`例え.jp` のような日本語のドメインや、
//     `例え.日本` のような国際化ドメインも、トップレベルドメインを限らずに拾う。
//   - `.` の代わりに句点（`。`・`｡`）を打ったもの。ふつうの文の区切りと見分けるため、句点の後が英字2文字以上（`例え。jp`）か、
//     文字2文字以上と `/`（`例え。日本/path`）のときだけ拾う。句点の後に日本語だけが続くもの（`例え。日本`）は文と見分けられず、拾わない。
//
// 国際化ドメインのラベルは、NFKC でそろえても結合文字（Unicode の M。`हिन्दी` の `ी` や `ที่` の `่`）で終わったり、
// 結合文字を含んだりする。また、ゼロ幅の接合子（U+200C・U+200D）を含むことがある。これらもラベルの文字として扱う。
// ドット・句点の後の部分は、先頭が文字で、続く文字か結合文字と合わせて2文字以上あれば拾う（`.भारत`）。
//
// 全角の文字は、あらかじめ foldFullWidth で半角にそろえてから使う。
var urlPattern = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.\-]*://|` +
	`[\p{L}\p{N}\p{M}][\p{L}\p{N}\p{M}\x{200C}\x{200D}\-]*(?:\.\p{L}[\p{L}\p{M}]+|[。｡][a-z]{2,}|[。｡]\p{L}[\p{L}\p{M}]+/))`)

// ContainsSensitiveText は、URL・メールアドレス・`@`・長い数字の並びを含む文かを返す。全角の文字は半角とみなして調べる。
// 含む文は、個人に結び付く情報の可能性があるため外部へ送らない。
func ContainsSensitiveText(text string) bool {
	folded := foldFullWidth(text)
	return strings.Contains(folded, "@") || urlPattern.MatchString(folded) || hasLongDigitRun(folded)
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
