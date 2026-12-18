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

func TestHasLongDigitRun(t *testing.T) {
	assert.False(t, hasLongDigitRun("123456"), "6 digits")
	assert.True(t, hasLongDigitRun("1234567"), "7 digits")
	assert.False(t, hasLongDigitRun("117 abc 4567"), "a word breaks the run")
	assert.True(t, hasLongDigitRun("123  456  789"), "separators in a row do not break the run")
	assert.True(t, hasLongDigitRun("090 - 1234 - 5678"))
	assert.False(t, hasLongDigitRun("12-34-56"), "6 digits across separators")
	assert.True(t, hasLongDigitRun("12-34-56-78"), "8 digits across separators")
}
