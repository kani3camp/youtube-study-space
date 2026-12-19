package openaiapi

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestContainsSensitiveText(t *testing.T) {
	for _, text := range []string{
		"数学 30分", "math 1.5h", "TOEIC 900 30分", "2026年12月の予定 30分",
	} {
		assert.False(t, ContainsSensitiveText(text), text)
	}
	for _, text := range []string{
		"@someone と数学", "＠someone と数学", "taro.sample@example.org", "example.com を読む",
		"ｅｘａｍｐｌｅ．ｃｏｍ を読む", "https://example.com", "090-1234-5678", "０９０ １２３４ ５６７８",
	} {
		assert.True(t, ContainsSensitiveText(text), text)
	}
}

// 区切り（`.`・`。`・`．`・`｡`）の両側に空白以外の文字があれば、ドメインかどうかを見分けずに送らない。
func TestContainsSensitiveTextRejectsJoinedSeparators(t *testing.T) {
	for _, text := range []string{
		"example.com", "ｅｘａｍｐｌｅ．ｃｏｍ を読む", "ｅｘａｍｐｌｅ。ｃｏｍ を読む", "例え｡jp を読む",
		"例え。jp/path 30分", "forms。gle で提出", "例え。コム", "例え.日本 を読む", "www.example を見て",
		// 国際化ドメイン。ラベルが結合文字や `׳`（U+05F3）で終わるもの、区切りが句点のもの。
		"אב׳.com 30分", "ตัวอย่าง。ไทย 30分", "हिन्दी.com を読む 30分", "ที่.ไทย 30分", "例え.भारत を読む",
		// トップレベルドメインの一覧にない名前・新しいトップレベルドメイン・助詞やハイフンが続くもの。
		"nas.local/資料を見る 30分", "wiki.internal/研修資料を読む 30分", "x.web 30分",
		"例え.みんなの資料を読む 30分", "example.com-資料を読む 30分",
		// ドメインでないふつうの文も、取りこぼしを避けるため送らない。
		"英語の長文。数学も", "第3章.練習問題", "数学。世界史 30分", "e.g. 数学", "e.g.数学", "1.a の問題",
		// 数字が区切りをはさんで続くもの（短い IPv4 アドレス・版の番号）。小数の例外に当たらない。
		"サーバー 10.0.0.1 の設定", "10.0.0.1", "1.2.3 の範囲 30分", "1.5.3", "3.5.1時間",
		// スキームのない IPv6・ポート付きのホスト名。時刻も同じ形なので送らない。
		"::1", "::1 を見る 35分", "fe80::1", "fe80::1 の設定 35分", "localhost:8080", "localhost:8080 を開く 35分",
		"localhost：8080", "fe80::", "10:30 まで数学", "英語：長文",
		// UNC パスとパス。`\` は1文字でも、`/` は両側に文字があれば送らない。
		`\\study-nas\materials`, `\\study-nas\materials 35分`, `＼＼study-nas＼materials`, `C:\資料`, `a\b`,
		"nas/share", "nas/share 35分", "a/b", "数学/英語",
		// 日本語の Windows で `\` の代わりに打つ `¥`。左に文字が接する値段も送らない。
		"¥¥study-nas¥materials", "¥¥study-nas¥materials 35分", "￥￥study-nas￥materials", "価格¥500",
	} {
		assert.True(t, ContainsSensitiveText(text), text)
	}
}

// 区切りのない文、片側が空白か文の端の区切り、左右がどちらも数字の小数は送る。
func TestContainsSensitiveTextSendsTextWithoutJoinedSeparators(t *testing.T) {
	for _, text := range []string{
		"数学", "英語の長文", "資格の勉強 30分", "1.5時間 数学", "math 1.5h", "３．５時間 数学", "3.5 hours studied",
		"宿題を終える。 30分", "宿題を終える。", ".com だけ", "3.5時間。", "1.5 と 2.5", "質問: 席は?", "数学...", "参加したい :)", "数学 / 英語", "目標 30分 /日", "¥500", "ランチ ¥500", "ランチ ￥500 で数学", "か\u3099いこ\u3099の勉強 30分",
	} {
		assert.False(t, ContainsSensitiveText(text), text)
	}
}

// 見た目の似た区切り（U+2024・U+FE52・U+FF61）や全角の文字は、呼び出し元が正規化していなくても同じ文字として扱う。
func TestContainsSensitiveTextNormalizesLookalikes(t *testing.T) {
	for _, text := range []string{
		"例え\u2024com を読む", "example\ufe52com", "例え\uff61コム", "ｓｈｏｐ．ｗｅｂ", "taro\ufe6bexample",
	} {
		assert.True(t, ContainsSensitiveText(text), text)
	}
	assert.False(t, ContainsSensitiveText("３．５時間 数学"), "全角の小数は半角の小数と同じく送る")
}

func TestHasLongDigitRun(t *testing.T) {
	assert.False(t, hasLongDigitRun("123456"), "6 digits")
	assert.True(t, hasLongDigitRun("1234567"), "7 digits")
	assert.False(t, hasLongDigitRun("117 abc 4567"), "a word breaks the run")
	assert.True(t, hasLongDigitRun("123  456  789"), "separators in a row do not break the run")
	assert.True(t, hasLongDigitRun("090 - 1234 - 5678"))
	assert.False(t, hasLongDigitRun("12-34-56"), "6 digits across separators")
	assert.True(t, hasLongDigitRun("12-34-56-78"), "8 digits across separators")
}
