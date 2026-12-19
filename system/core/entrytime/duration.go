package entrytime

import (
	"math"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"app.modules/core/openaiapi"
)

// maxWorkNameRunes は、外部へ送る作業名の最大文字数。
const maxWorkNameRunes = 200

// Candidate は、時間の長さの表記をちょうど1つ含み、その意味を AI に聞いてよい作業名。
type Candidate struct {
	// WorkName は、全角の英数字などと空白をそろえた作業名。時間の表記を含む。
	WorkName string
	// Expression は、作業名の中の時間の表記（「30分」「1 hour」など）。
	Expression string
	// Minutes は、Expression を分に直した値。
	Minutes int

	before, after string // 作業名のうち、時間の表記の前と後ろ
}

// Detect は、作業名から時間の長さの表記を1つ取り出す。次のどれかに当たれば false を返す。
//   - 時間の表記がない、または2つ以上ある
//   - 分に直した値が minMinutes〜maxMinutes に入らない
//   - 長すぎる、または URL・メールアドレス・長い数字などを含み、外部へ送れない
//
// ここで決めるのは文字だけで分かることに限る。「60分の動画」のような意味の判断は AI に任せ、規則を足さない。
func Detect(workName string, minMinutes, maxMinutes int) (Candidate, bool) {
	name := []rune(strings.Join(strings.Fields(norm.NFKC.String(workName)), " "))
	if len(name) > maxWorkNameRunes || openaiapi.ContainsSensitiveText(string(name)) {
		return Candidate{}, false
	}
	found := findDurations(name)
	if len(found) != 1 {
		return Candidate{}, false
	}
	d := found[0]
	minutes := math.RoundToEven(d.minutes)
	if minutes < float64(minMinutes) || minutes > float64(maxMinutes) {
		return Candidate{}, false
	}
	return Candidate{
		WorkName:   string(name),
		Expression: string(name[d.start:d.end]),
		Minutes:    int(minutes),
		before:     string(name[:d.start]),
		after:      string(name[d.end:]),
	}, true
}

// duration は、作業名の [start, end) にある時間の長さの表記。
type duration struct {
	start, end int
	minutes    float64
}

// findDurations は、時間の長さの表記を前から順に、重なりなく取り出す。name は NFKC でそろえてあること。
func findDurations(name []rune) []duration {
	text := make(runes, len(name))
	for i, r := range name {
		text[i] = unicode.ToLower(r)
	}
	var found []duration
	for pos := 0; pos < len(text); {
		d, ok := text.durationAt(pos)
		if !ok {
			pos++
			continue
		}
		pos = d.end
		found = append(found, d)
	}
	return found
}

// runes は、小文字にした作業名。位置は文字単位で数える。
type runes []rune

// durationAt は、pos から始まる時間の長さの表記を読む。
func (t runes) durationAt(pos int) (duration, bool) {
	// 半小時 / 半個小時 / 半時間
	if t.at(pos) == '半' {
		if end, ok := t.word(t.skipSpaces(t.skipOne(pos+1, "個个")), "小時", "小时", "時間"); ok {
			return duration{pos, end, 30}, true
		}
		return duration{}, false
	}

	value, afterNumber, ok := t.number(pos)
	if !ok {
		return duration{}, false
	}
	next := t.skipSpaces(afterNumber)
	// 1個半小時
	if counter := t.skipOne(next, "個个"); counter > next && t.at(counter) == '半' {
		if end, ok := t.word(t.skipSpaces(counter+1), "小時", "小时"); ok {
			return duration{pos, end, value*60 + 30}, true
		}
	}
	if afterHour, ok := t.hourUnit(t.skipOne(next, "個个")); ok {
		if end, extra, ok := t.hourRemainder(afterHour); ok {
			return duration{pos, end, value*60 + extra}, true
		}
	}
	if !t.followsClockHour(pos) {
		// 「3m」は長さ（メートル）かもしれないため、数に直接つながる m は 5 の倍数だけを分と読む。
		end, ok := t.minuteUnit(afterNumber)
		isBareM := end == afterNumber+1 && t.at(afterNumber) == 'm'
		if ok && (!isBareM || math.Mod(value, 5) == 0) {
			return duration{pos, end, value}, true
		}
	}
	return duration{}, false
}

// number は、pos から始まる数（小数を含む）を読む。数の途中からは読まない。
func (t runes) number(pos int) (value float64, end int, ok bool) {
	if !isDigit(t.at(pos)) || isDigit(t.at(pos-1)) || t.at(pos-1) == '.' {
		return 0, 0, false
	}
	end = t.skipDigits(pos)
	if t.at(end) == '.' && isDigit(t.at(end+1)) {
		end = t.skipDigits(end + 1)
	}
	value, err := strconv.ParseFloat(string(t[pos:end]), 64)
	return value, end, err == nil
}

// hourUnit は「時間」「hour」「h」などを読む。
func (t runes) hourUnit(pos int) (end int, ok bool) {
	next := t.skipSpaces(pos)
	if end, ok := t.word(next, "時間", "시간", "小時", "小时"); ok {
		return end, true
	}
	if end, ok := t.latinWord(next, "hours", "hour", "hrs", "hr"); ok {
		return end, true
	}
	return t.latinWord(pos, "h")
}

// hourRemainder は、時間の単位に続く「半」「30分」を読み、足す分と終わりの位置を返す。長い読み方を優先する。
func (t runes) hourRemainder(pos int) (end int, extra float64, ok bool) {
	if half, ok := t.word(t.skipSpaces(pos), "半", "반"); ok {
		if end, extra, ok := t.optionalMinutes(half); ok {
			return end, 30 + extra, true
		}
	}
	return t.optionalMinutes(pos)
}

// optionalMinutes は、続く「30分」「and 30 minutes」を読む。なければ pos で終わる。
func (t runes) optionalMinutes(pos int) (end int, extra float64, ok bool) {
	start := t.skipSpaces(pos)
	if and, ok := t.word(start, "and "); ok {
		start = t.skipSpaces(and)
	}
	if isDigit(t.at(start)) {
		digits := t.skipDigits(start)
		if end, ok := t.minuteUnit(digits); ok {
			if value, err := strconv.ParseFloat(string(t[start:digits]), 64); err == nil {
				return end, value, true
			}
		}
	}
	return pos, 0, t.canEndDuration(pos)
}

// minuteUnit は「分」「min」「m」などを読む。長さではない続き方をするものは読まない。
func (t runes) minuteUnit(pos int) (end int, ok bool) {
	next := t.skipSpaces(pos)
	for _, unit := range []string{"分鐘", "分钟", "分間", "分", "분"} {
		if end, ok := t.word(next, unit); ok && t.canEndDuration(end) {
			return end, true
		}
	}
	end, ok = t.latinWord(next, "minutes", "minute", "mins", "min")
	if !ok {
		end, ok = t.latinWord(pos, "m")
	}
	return end, ok && t.canEndDuration(end)
}

// canEndDuration は、pos で時間の表記が終わってよいかを返す。
// 「1時間目」「30分前」「5分の1」は長さではない（「2時間目標」は長さとして読む）。
func (t runes) canEndDuration(pos int) bool {
	switch t.at(pos) {
	case '前':
		return false
	case '目':
		return t.at(pos+1) == '標'
	case 'の':
		return !isDigit(t.at(pos + 1))
	}
	return true
}

// followsClockHour は、直前が「9時」のような時刻かを返す。「9時30分」の「30分」は長さではない。
func (t runes) followsClockHour(pos int) bool {
	if t.at(pos-1) == ' ' {
		pos--
	}
	return strings.ContainsRune("時시點点", t.at(pos-1))
}

// word は、pos から始まる語を前から順に試し、最初に合った語の終わりを返す。
func (t runes) word(pos int, words ...string) (end int, ok bool) {
	for _, word := range words {
		w := []rune(word)
		if pos+len(w) <= len(t) && string(t[pos:pos+len(w)]) == word {
			return pos + len(w), true
		}
	}
	return 0, false
}

// latinWord は、英字が続かない語だけを読む。
func (t runes) latinWord(pos int, words ...string) (end int, ok bool) {
	for _, word := range words {
		if end, ok := t.word(pos, word); ok && (t.at(end) < 'a' || t.at(end) > 'z') {
			return end, true
		}
	}
	return 0, false
}

func (t runes) skipOne(pos int, chars string) int {
	if strings.ContainsRune(chars, t.at(pos)) {
		return pos + 1
	}
	return pos
}

func (t runes) skipSpaces(pos int) int {
	for t.at(pos) == ' ' {
		pos++
	}
	return pos
}

func (t runes) skipDigits(pos int) int {
	for isDigit(t.at(pos)) {
		pos++
	}
	return pos
}

// at は pos の文字を返す。範囲の外では 0 を返す。
func (t runes) at(pos int) rune {
	if pos < 0 || pos >= len(t) {
		return 0
	}
	return t[pos]
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }
