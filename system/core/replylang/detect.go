// Package replylang は、発言の言葉（コマンドを除いた作業名など）から、返事に使う言語を決める。
// 状態を持たず、記録も通信もしない。
//
// 日本語の発言にほかの言語で返さないことを優先し、決めきれない発言は日本語とする。中国語・韓国語の見落としは許す。
package replylang

import (
	"slices"
	"strings"
)

// Language は、返事に使う言語。
type Language string

const (
	Japanese           Language = "ja"
	TraditionalChinese Language = "zh-Hant"
	Korean             Language = "ko"
)

const (
	skip = iota // 読み飛ばす
	supporting
	decisive
)

// supportingThreshold は、1つでは決めない手がかりが何種類そろえば中国語とみなすか。
const supportingThreshold = 2

type entry struct {
	runes  []rune
	weight int
}

var (
	wordsByFirst = buildWords()
	japaneseSet  = runeSet(japaneseOnly)
	simplified   = runeSet(simplifiedOnly)
)

func runeSet(s string) map[rune]struct{} {
	set := make(map[rune]struct{}, len(s)/3)
	for _, r := range s {
		set[r] = struct{}{}
	}
	return set
}

func buildWords() map[rune][]entry {
	words := map[rune][]entry{}
	add := func(word string, weight int) {
		runes := []rune(word)
		words[runes[0]] = append(words[runes[0]], entry{runes, weight})
	}
	for _, w := range japaneseWords {
		add(w, skip)
	}
	for _, w := range decisiveWords {
		add(w, decisive)
	}
	for _, w := range supportingWords {
		add(w, supporting)
	}
	for _, r := range decisiveChars {
		add(string(r), decisive)
	}
	for _, r := range supportingChars {
		add(string(r), supporting)
	}
	return words
}

// Detect は、text に使われている言語を返す。決めきれないときは Japanese を返す。
//
//  1. かな、日本でだけ使う字体の漢字、漢字の異体字の指定があれば日本語。
//  2. ハングルがあれば、漢字がなく、韓国語の勉強を表す語もないときだけ韓国語。
//  3. 簡体字があれば日本語（返事の文が繁体字しかなく、中国語を学ぶ日本の人も簡体字をよく使うため）。
//  4. 決め手が1つ、または弱い手がかりが2種類あれば繁体字中国語。漢字が standaloneWords だけのときも同じ。
func Detect(text string) Language {
	var hangul, han, simplifiedFound bool
	runes := []rune(text)
	for i, r := range runes {
		switch {
		case isKana(r), r == '々', r == '〆', r >= 0xE0100 && r <= 0xE01EF:
			return Japanese
		case r >= 0xAC00 && r <= 0xD7A3: // 字母だけ（ㅋㅋ や、顔文字の ㅂ）は日本でも使うので数えない
			hangul = true
		case isHan(r):
			han = true
			if _, ok := japaneseSet[r]; ok {
				return Japanese
			}
			// 異体字セレクタは、漢字の直後にあるときだけ字形の指定とみなす（U+FE0F は絵文字の指定で、誤って付くことがある）。
			if i+1 < len(runes) && runes[i+1] >= 0xFE00 && runes[i+1] <= 0xFE0D {
				return Japanese
			}
			if _, ok := simplified[r]; ok {
				simplifiedFound = true
			}
		}
	}
	if hangul && !han {
		if containsAny(runes, koreanStudyWords) {
			return Japanese
		}
		return Korean
	}
	if simplifiedFound || !isChinese(runes) && !onlyStandaloneWords(runes) {
		return Japanese
	}
	return TraditionalChinese
}

// koreanStudyWords は、韓国語を勉強している日本の人が作業名に書く語。韓国の人は自分の言語を「한국어」とはふつう書かない。
var koreanStudyWords = [][]rune{[]rune("한국어"), []rune("한글"), []rune("토픽")}

// standaloneWords は、漢字がこの語だけのときに中国語とみなす語。
// 日本の旧字体と同じ字だが、台湾の人が作業名によく書く。学校名など、ほかの漢字が並ぶときは手がかりにしない。
var standaloneWords = []string{"數學", "讀書"}

// onlyStandaloneWords は、漢字の続きがすべて standaloneWords のどれかに等しいか。漢字以外（空白・数字・絵文字・英字）は区切りとして扱う。
func onlyStandaloneWords(runes []rune) bool {
	runs := strings.FieldsFunc(string(runes), func(r rune) bool { return !isHan(r) })
	for _, run := range runs {
		if !slices.Contains(standaloneWords, run) {
			return false
		}
	}
	return len(runs) > 0
}

// isChinese は、左から順に最も長く一致する語を取り出し、重なりなく手がかりを数える。
func isChinese(runes []rune) bool {
	if hasBopomofo(runes) {
		return true
	}
	seen := map[string]struct{}{}
	for i := 0; i < len(runes); {
		var best entry
		for _, e := range wordsByFirst[runes[i]] {
			if len(e.runes) > len(best.runes) && hasPrefix(runes[i:], e.runes) {
				best = e
			}
		}
		if best.runes == nil {
			// 「寫code」のように、寫 の直後が英字なら、日本語の旧字体ではなく中国語の「書く」とみなす。
			if runes[i] == '寫' && i+1 < len(runes) && isASCIILetter(runes[i+1]) {
				return true
			}
			i++
			continue
		}
		switch best.weight {
		case decisive:
			return true
		case supporting:
			seen[string(best.runes)] = struct{}{}
			if len(seen) >= supportingThreshold {
				return true
			}
		}
		i += len(best.runes)
	}
	return false
}

// hasBopomofo は、注音が文の中で使われているか。学習で並べた「ㄅㄆㄇ」と、顔文字の腕（ㄟ・ㄏ）は数えない。
func hasBopomofo(runes []rune) bool {
	for i := 0; i < len(runes); i++ {
		if !isBopomofo(runes[i]) {
			continue
		}
		start := i
		for i < len(runes) && isBopomofo(runes[i]) {
			i++
		}
		run := runes[start:i]
		if hasPrefix(run, []rune("ㄅㄆㄇ")) {
			continue
		}
		if len(run) >= 2 {
			return true
		}
		nextToHan := start > 0 && isHan(runes[start-1]) || i < len(runes) && isHan(runes[i])
		if nextToHan && run[0] != 'ㄟ' && run[0] != 'ㄏ' {
			return true
		}
	}
	return false
}

func isKana(r rune) bool {
	return r >= 0x3041 && r <= 0x3096 || r >= 0x309D && r <= 0x309F || // ひらがな
		r >= 0x30A1 && r <= 0x30FA || r >= 0x30FC && r <= 0x30FF || // カタカナ（・は除く）
		r >= 0x31F0 && r <= 0x31FF ||
		r >= 0xFF66 && r <= 0xFF9D // 半角カナ（濁点・半濁点は除く）
}

func isHan(r rune) bool {
	return r >= 0x4E00 && r <= 0x9FFF || r >= 0x3400 && r <= 0x4DBF || r >= 0xF900 && r <= 0xFAFF || r >= 0x20000 && r <= 0x3FFFF
}

func isASCIILetter(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }

func isBopomofo(r rune) bool { return r >= 0x3105 && r <= 0x312F || r >= 0x31A0 && r <= 0x31BF }

func hasPrefix(s, prefix []rune) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i, r := range prefix {
		if s[i] != r {
			return false
		}
	}
	return true
}

func containsAny(s []rune, words [][]rune) bool {
	for i := range s {
		for _, w := range words {
			if hasPrefix(s[i:], w) {
				return true
			}
		}
	}
	return false
}
