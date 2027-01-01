package replylang

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
)

func TestDetectContracts(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       Language
	}{
		{"言葉なし", "", Japanese},
		{"かながあれば日本語", "我們の作業", Japanese},
		{"半角カナ", "寫作業ﾁｭｳ", Japanese},
		{"濁点を分けたかな", "寫作業か\u3099", Japanese},
		{"日本の字体があれば日本語", "看書 受験", Japanese},
		{"旧字体は何字でも日本語", "慶應義塾大學 經濟學部 會計學 數學 讀書", Japanese},
		{"數學だけ", "數學", TraditionalChinese},
		{"讀書だけ（絵文字と数字つき）", "讀書📚 2", TraditionalChinese},
		{"2つを並べる", "讀書 數學", TraditionalChinese},
		{"学校名と一緒", "國學院大學 數學", Japanese},
		{"後ろに漢字が続く", "數學科", Japanese},
		{"日本の字体と一緒", "數學 図書館", Japanese},
		{"日本の新字体", "数学", Japanese},
		{"決め手の1字", "我們", TraditionalChinese},
		{"決め手の語", "寫作業", TraditionalChinese},
		{"弱い手がかり1種類", "考試", Japanese},
		{"同じ弱い手がかりのくり返し", "考試 考試 考試", Japanese},
		{"弱い手がかり2種類", "明天 考試", TraditionalChinese},
		{"日本でも使うあいさつ", "你好", Japanese},
		{"この字だけでは決めない", "横這", Japanese},
		{"簡体字の文", "我们在写作业吗", Japanese},
		{"互換漢字は手がかりにしない", "\uFA19\uFA1A\uFA10", Japanese}, // 神・祥・塚
		{"互換漢字がまじった中国語", "\uFA19 我們", TraditionalChinese},
		{"漢字の異体字の指定", "葛\U000E0100 看書", Japanese},
		{"漢字の標準の異体字", "神\uFE00", Japanese},
		{"絵文字の指定は無関係", "寫作業❤\uFE0F", TraditionalChinese},
		{"全角英数", "ＯＫ　看書　１２", TraditionalChinese},
		{"全角英数だけ", "ＴＯＥＩＣ", Japanese},
		{"注音まじり", "好ㄉ", TraditionalChinese},
		{"注音の練習", "ㄅㄆㄇㄈ", Japanese},
		{"注音を使う顔文字", "(ﾟ∀ﾟ)ㄏ作業", Japanese},
		{"ハングル", "공부", Korean},
		{"字母だけ", "ㅋㅋㅋ", Japanese},
		{"ハングルを使う顔文字", "(๑•̀ㅂ•́)و 作業", Japanese},
		{"日本の人の韓国語の勉強", "한국어 勉強", Japanese},
		{"ハングルとかな", "방탄소년단 の曲", Japanese},
		{"壊れた文字列", "\xff\xfe看\x80", Japanese},
	} {
		if got := Detect(tc.text); got != tc.want {
			t.Errorf("%s: Detect(%q) = %s、期待 %s", tc.name, tc.text, got, tc.want)
		}
	}
}

// TestLists は、一覧の矛盾（重複、日本の字体や簡体字を含むために絶対に使われない語）を見つける。
func TestLists(t *testing.T) {
	seen := map[string]bool{}
	all := slices.Concat(decisiveWords, supportingWords, japaneseWords)
	for _, r := range decisiveChars + supportingChars {
		all = append(all, string(r))
	}
	for _, w := range all {
		if seen[w] {
			t.Errorf("重複: %s", w)
		}
		seen[w] = true
	}
	for _, w := range slices.Concat(decisiveWords, supportingWords) {
		for _, r := range w {
			if strings.ContainsRune(japaneseOnly, r) || strings.ContainsRune(simplifiedOnly, r) {
				t.Errorf("使われない語: %s", w)
			}
		}
	}
}

// TestRandom は、どんな文字の並びでも異常終了しないことを確かめる。
func TestRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	alphabet := []rune("我們寫作業考試數學ㄅㄆㄇㄏ한ㅋか々\uFE0F\U000E0100a1 😀图験讀你好")
	for range 300_000 {
		runes := make([]rune, rng.Intn(12))
		for i := range runes {
			runes[i] = alphabet[rng.Intn(len(alphabet))]
		}
		text := string(runes)
		if got := Detect(text); got != Japanese && strings.ContainsAny(text, "か々験") {
			t.Fatalf("日本の字があるのに %s: %q", got, text)
		}
	}
}
