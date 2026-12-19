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

// 句点で区切ったドメインと国際化ドメインも、ドメイン名らしいものとして送らない。
func TestContainsSensitiveTextCatchesJapaneseDomains(t *testing.T) {
	for _, text := range []string{
		"例え。jp/path 30分", "例え｡jp を読む", "forms。gle で提出", "例え.日本 を読む", "例え。日本/path 30分",
		"ｅｘａｍｐｌｅ。ｃｏｍ を読む", "xn--r8jz45g.xn--wgv71a 30分",
	} {
		assert.True(t, ContainsSensitiveText(text), text)
	}
	// 句点で終わるふつうの文は、続きが英字でもドメインとみなさない。
	for _, text := range []string{"数学。英語 30分", "宿題を終える。 30分", "数学。テスト勉強 1h"} {
		assert.False(t, ContainsSensitiveText(text), text)
	}
}

// 結合文字（Unicode の M）で終わる・含むラベルの国際化ドメインも、スキームがなくても送らない。
// ふつうの日本語の作業名や文は、これまでどおり送る。
func TestContainsSensitiveTextCatchesDomainsWithCombiningMarks(t *testing.T) {
	for _, text := range []string{
		"हिन्दी.com を読む 30分", "例え.भारत を読む", "தமிழ்.இந்தியா 30分", "ที่.ไทย 30分",
		"क्\u200c.com 30分", "例え。भारत/path", "ｈｉｎｄｉ.भारत 30分",
	} {
		assert.True(t, ContainsSensitiveText(text), text)
	}
	for _, text := range []string{
		"数学", "英語の長文", "資格の勉強 30分", "数学。英語 30分", "3.5 hours studied", "e.g. 数学",
		"か\u3099いこ\u3099の勉強 30分",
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
