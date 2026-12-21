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

// ContainsSensitiveText は、URL・ドメイン名・IP アドレス・パス・メールアドレス・`@`・長い数字の並びを含む文かを返す。
// 含む文は、個人に結び付く情報の可能性があるため外部へ送らない。
// `\` は、1文字でも含めば送らない。UNC パス（`\\study-nas\materials`）のように、ドットのないホスト名を含むことがあるため。
//
// 調べる前に NFKC でそろえる。全角の英数字・記号（`．`・`：`・`＠`）や、見た目の似た文字（`․` U+2024・`﹒` U+FE52・`｡` U+FF61）を、
// 呼び出し元（時間の読み取り・案内の判定）が正規化しているかによらず、同じ文字として扱うため。
func ContainsSensitiveText(text string) bool {
	normalized := norm.NFKC.String(text)
	return strings.Contains(normalized, "@") || schemePattern.MatchString(normalized) ||
		strings.Contains(normalized, `\`) || hasJoinedSeparator(normalized) || hasLongDigitRun(normalized)
}

// hasJoinedSeparator は、ホスト名・アドレス・パスの区切りになる文字（`.`・`。`・`:`・`/`・`¥`）を、文字にはさまれた形で含む文かを返す。
// 区切りは、ドメイン名の区切りとして IDNA が認める4種（`.`・`。`・`．`・`｡`。NFKC でそろえた後は `.` と `。`）と、
// IPv6 アドレスやポート番号の区切りの `:`、パスの区切りの `/` と `¥`（日本語の Windows では `\` が `¥` と表示され、
// そのまま `¥` と打つ人がいる。全角の `￥` は NFKC で `¥` になる）。続けて並んだ区切りは、まとめて1つの並びとして扱う。
//
// ドメインやアドレスかどうかは見分けない。トップレベルドメインの一覧にない名前（`nas.local`）、一覧より新しいトップレベルドメイン、
// 助詞やハイフンを続けて書いたもの（`例え.みんなの資料`・`example.com-資料`）、国際化ドメインの多様な文字、
// IPv6（`fe80::1`）、ポート付きのホスト名（`localhost:8080`）、パス（`nas/share`）など、見分けようとすると取りこぼしが残るため。
// 送らなければ AI を使わないだけで利用者に害はないので、ふつうの文（`英語の長文。数学も`・`数学/英語`）、時刻（`10:30`）、
// 左に文字が接する値段（`価格¥500`）も送らない側に倒す。
//   - 区切りの並びの両側に、空白以外の文字があれば含むとみなす。
//   - 同じ区切りの並びに `:` が2個以上ある並び（IPv6 の省略 `::`）は、片側だけに文字があっても含むとみなす（`::1`）。
//   - 例外は、区切りが `.` 1個だけの小数（`1.5h`・`3.5時間`）だけとする。数字が区切りをはさんで続くもの（`10.0.0.1`・`1.2.3`）は、
//     IP アドレスや番号の可能性があるため例外にしない。
func hasJoinedSeparator(text string) bool {
	runes := []rune(text)
	for start := 0; start < len(runes); {
		if !isSeparator(runes[start]) {
			start++
			continue
		}
		end := separatorRunEnd(runes, start)
		left, right := hasTextBefore(runes, start), hasTextAfter(runes, end)
		switch {
		case strings.Count(string(runes[start:end+1]), ":") >= 2 && (left || right):
			return true
		case left && right && !isDecimalPoint(runes, start, end):
			return true
		}
		start = end + 1
	}
	return false
}

func isSeparator(r rune) bool {
	return r == '.' || r == '\u3002' || r == ':' || r == '/' || r == '¥'
}

// separatorRunEnd は、start から続けて並んだ区切りの最後の位置を返す。
func separatorRunEnd(runes []rune, start int) int {
	end := start
	for end+1 < len(runes) && isSeparator(runes[end+1]) {
		end++
	}
	return end
}

func hasTextBefore(runes []rune, i int) bool {
	return i > 0 && !unicode.IsSpace(runes[i-1])
}

func hasTextAfter(runes []rune, i int) bool {
	return i+1 < len(runes) && !unicode.IsSpace(runes[i+1])
}

// isDecimalPoint は、runes[start:end+1] の区切りの並びが、区切り1個だけの小数の小数点かを返す。両側に文字があること。
// 左右の数字の並びの外側に、両側に文字がある別の区切りが続くとき（`10.0.0.1`・`1.5.3`）は小数とみなさない。
// 文末の句点（`3.5.`）のように、外側の区切りの片側が空白か文の端なら、小数とみなす。
func isDecimalPoint(runes []rune, start, end int) bool {
	if start != end || runes[start] != '.' || !isASCIIDigit(runes[start-1]) || !isASCIIDigit(runes[end+1]) {
		return false
	}
	left := start - 1
	for left > 0 && isASCIIDigit(runes[left-1]) {
		left--
	}
	right := end + 1
	for right+1 < len(runes) && isASCIIDigit(runes[right+1]) {
		right++
	}
	return !isJoinedSeparatorAt(runes, left-1) && !isJoinedSeparatorAt(runes, right+1)
}

// isJoinedSeparatorAt は、runes[i] が区切りで、その区切りの並びの両側に空白以外の文字があるかを返す。
func isJoinedSeparatorAt(runes []rune, i int) bool {
	if i < 0 || i >= len(runes) || !isSeparator(runes[i]) {
		return false
	}
	start := i
	for start > 0 && isSeparator(runes[start-1]) {
		start--
	}
	return hasTextBefore(runes, start) && hasTextAfter(runes, separatorRunEnd(runes, i))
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
