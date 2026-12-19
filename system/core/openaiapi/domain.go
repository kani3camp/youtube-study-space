package openaiapi

import (
	"strings"
	"unicode"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// containsDomain は、ドメイン名らしいもの（`example.com`・`例え。コム`・`ตัวอย่าง。ไทย`）を含む文かを返す。
//
// ドメインらしさは、ラベルの文字の種類ではなく、区切りの後のラベルが実在のトップレベルドメインかで決める。
// 国際化ドメインのラベルには、結合文字やゼロ幅の接合子、`׳` のような記号など、文字の種類で数えきれないものが入るため。
//   - 区切りは IDNA が認める4種（`.`・`。`・`．`・`｡`）。`．` は foldFullWidth で `.` にそろえてから調べる。
//   - 区切りの左に、空白と区切り以外の文字が1文字以上あること。左のラベルの文字の種類は問わない。
//   - 区切りの右に続く文字（文字・結合文字・数字・ハイフン・ゼロ幅の接合子）の並びのうち、文字の種類（Unicode の用字）や
//     数字との境目で切った先頭部分のどれかが、公開のトップレベルドメイン（Public Suffix List の ICANN の部）なら、ドメインとみなす。
//     日本語の文では、ドメインの後に空白を置かずに続けることがある（`例え。コムを読む`）ため、境目でも切る。
//     同じ用字が続く語（`。世界史`）は、語全体で調べるので、先頭の `世界` だけでドメインとはみなさない。
//
// 実在しないトップレベルドメイン（`第3章.練習問題` の `練習問題`）は、ドメインとみなさない。
// ただし `www` で始まる名前（`www.example`）は、トップレベルドメインを書いていなくてもドメインとみなす。
func containsDomain(text string) bool {
	runes := []rune(text)
	for i, r := range runes {
		if !isLabelSeparator(r) || i == 0 || unicode.IsSpace(runes[i-1]) || isLabelSeparator(runes[i-1]) {
			continue
		}
		if startsWithWWW(runes[:i]) {
			return true
		}
		for _, label := range tldCandidates(runes[i+1:]) {
			if isPublicTLD(label) {
				return true
			}
		}
	}
	return false
}

// startsWithWWW は、区切りの左のラベル left が `www` かを返す。
func startsWithWWW(left []rune) bool {
	n := len(left)
	if n < 3 || !strings.EqualFold(string(left[n-3:]), "www") {
		return false
	}
	return n == 3 || !isLabelRune(left[n-4])
}

// isLabelSeparator は、IDNA がラベルの区切りとして認める文字かを返す。
func isLabelSeparator(r rune) bool {
	return r == '.' || r == '\u3002' || r == '\uff0e' || r == '\uff61'
}

// tldCandidates は、区切りの直後の文字の並び rest から、トップレベルドメインとして調べる先頭部分を短い順に返す。
func tldCandidates(rest []rune) []string {
	var candidates []string
	previous := ""
	for i, r := range rest {
		if !isLabelRune(r) {
			break
		}
		kind := runeKind(r, previous)
		if i > 0 && kind != previous {
			candidates = append(candidates, string(rest[:i]))
		}
		previous = kind
		if i == len(rest)-1 || !isLabelRune(rest[i+1]) {
			candidates = append(candidates, string(rest[:i+1]))
		}
	}
	return candidates
}

// isLabelRune は、ラベルの一部として続けて読む文字かを返す。
func isLabelRune(r rune) bool {
	return unicode.In(r, unicode.L, unicode.M, unicode.N) || r == '-' || r == '\u200c' || r == '\u200d'
}

// runeKind は、先頭部分を切る境目を決めるための文字の種類を返す。数字は "digit"、文字はその用字の名前。
// 結合文字・ハイフン・ゼロ幅の接合子と、どの用字にも属さない文字（長音の `ー` など）は、前の文字の種類に続ける。
func runeKind(r rune, previous string) string {
	if unicode.IsNumber(r) {
		return "digit"
	}
	if unicode.IsLetter(r) {
		for name, table := range unicode.Scripts {
			if name != "Common" && name != "Inherited" && unicode.Is(table, r) {
				return name
			}
		}
	}
	return previous
}

// isPublicTLD は、label が公開のトップレベルドメインかを返す。IDNA で ASCII に直せないときは、小文字にした元の文字列で調べる。
// Public Suffix List には、トップレベルドメインそのものでなく、その下のラベルだけを規則に持つもの（`*.ck`）もあるため、
// 1段下の名前の公開接尾辞が、ICANN の規則でこのトップレベルドメインに属するかで決める。
func isPublicTLD(label string) bool {
	ascii, err := idna.Lookup.ToASCII(label)
	if err != nil {
		ascii = strings.ToLower(label)
	}
	if ascii == "" || strings.Contains(ascii, ".") {
		return false
	}
	suffix, icann := publicsuffix.PublicSuffix("example." + ascii)
	return icann && (suffix == ascii || strings.HasSuffix(suffix, "."+ascii))
}
