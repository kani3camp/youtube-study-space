package entrytime

import (
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// removableWords は、時間の表記と一緒に作業名から除いてよい短い語と記号。
// これ以外の語が消えた作業名は使わない。指示文と合わせて試験した組み合わせなので、評価し直さずに変えない。
var removableWords = []string{
	"ほど", "くらい", "ぐらい", "程度", "だけ", "ずつ", "から", "まで", "のみ", "ばかり", "とか",
	"で", "の", "に", "は", "を", "約", "约",
	"동안", "정도", "쯤", "만", "간", "左右", "內", "内", "的",
	"for", "of", "about", "around", "approx", "approximately", "just", "only", "within", "in",
	"(", ")", "[", "]", "【", "】", "「", "」", "『", "』",
	",", "、", "。", ".", ":", ";", "-", "–", "—", "~", "〜", "・", "/", "|",
}

// canDerive は、workName が、元の作業名から時間の表記とその前後の短い語だけを除いたものかを返す。
// 大文字・小文字、全角・半角、空白の違いは無視する。新しい文字、順番の違い、作業の中身が消えたものは通さない。
func (c Candidate) canDerive(workName string) bool {
	want := squash(workName)
	before, after := squash(c.before), squash(c.after)
	keepBefore := removableSuffixes(before)
	dropAfter := removablePrefixes(after)
	for i := range keepBefore {
		for j := range dropAfter {
			if keepBefore[i] && dropAfter[j] && slices.Equal(slices.Concat(before[:i], after[j:]), want) {
				return true
			}
		}
	}
	return false
}

// removableSuffixes の i 番目は、text[i:] が除いてよい語だけの連なりかを表す。
func removableSuffixes(text []rune) []bool {
	ok := make([]bool, len(text)+1)
	ok[len(text)] = true
	for i := len(text) - 1; i >= 0; i-- {
		for _, word := range removableWords {
			w := []rune(word)
			if i+len(w) <= len(text) && ok[i+len(w)] && slices.Equal(text[i:i+len(w)], w) {
				ok[i] = true
				break
			}
		}
	}
	return ok
}

// removablePrefixes の j 番目は、text[:j] が除いてよい語だけの連なりかを表す。
func removablePrefixes(text []rune) []bool {
	ok := make([]bool, len(text)+1)
	ok[0] = true
	for i := range text {
		if !ok[i] {
			continue
		}
		for _, word := range removableWords {
			w := []rune(word)
			if i+len(w) <= len(text) && slices.Equal(text[i:i+len(w)], w) {
				ok[i+len(w)] = true
			}
		}
	}
	return ok
}

// squash は、比較のために表記をそろえて空白を除く。
func squash(s string) []rune {
	return []rune(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, strings.ToLower(norm.NFKC.String(s))))
}
