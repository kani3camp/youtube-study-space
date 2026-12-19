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
	} {
		assert.True(t, ContainsSensitiveText(text), text)
	}
}

// 区切りのない文、片側が空白か文の端の区切り、左右がどちらも数字の小数は送る。
func TestContainsSensitiveTextSendsTextWithoutJoinedSeparators(t *testing.T) {
	for _, text := range []string{
		"数学", "英語の長文", "資格の勉強 30分", "1.5時間 数学", "math 1.5h", "３．５時間 数学", "3.5 hours studied",
		"宿題を終える。 30分", "宿題を終える。", ".com だけ", "か\u3099いこ\u3099の勉強 30分",
	} {
		assert.False(t, ContainsSensitiveText(text), text)
	}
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
