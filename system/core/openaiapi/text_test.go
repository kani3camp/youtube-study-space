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

// 区切りの後のラベルが実在のトップレベルドメインなら、区切りの種類（`.`・`。`・`．`・`｡`）や左のラベルの文字の種類によらず送らない。
func TestContainsSensitiveTextCatchesDomainsByTheirTLD(t *testing.T) {
	for _, text := range []string{
		"example.com", "ｅｘａｍｐｌｅ．ｃｏｍ を読む", "ｅｘａｍｐｌｅ。ｃｏｍ を読む", "例え｡jp を読む",
		"例え。jp/path 30分", "forms。gle で提出", "例え。コム", "例え。コムを読む 30分", "例え.みんな を読む",
		"xn--r8jz45g.xn--tckwe 30分", "EXAMPLE.COM 30分", "example.comを読む", "example.ck 30分", "www.example を見て", "ＷＷＷ。example",
		// 国際化ドメイン。ラベルが結合文字や `׳`（U+05F3）で終わるもの、区切りが句点のもの。
		"אב׳.com 30分", "ตัวอย่าง。ไทย 30分", "हिन्दी.com を読む 30分", "ที่.ไทย 30分", "例え.भारत を読む",
		"தமிழ்.இந்தியா 30分", "क्\u200c.com 30分", "例え。भारत/path",
	} {
		assert.True(t, ContainsSensitiveText(text), text)
	}
}

// 区切りの後が実在のトップレベルドメインでない文は、ふつうの文として送る。
func TestContainsSensitiveTextSendsOrdinaryText(t *testing.T) {
	for _, text := range []string{
		"数学", "英語の長文", "資格の勉強 30分", "英語の長文。数学も", "第3章.練習問題", "数学。英語 30分",
		"宿題を終える。 30分", "数学。テスト勉強 1h", "数学。世界史 30分", "3.5 hours studied", "e.g. 数学",
		"math 1.5h", ".com だけ", "awww.例え", "例え.zzzz 30分", "か\u3099いこ\u3099の勉強 30分",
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
