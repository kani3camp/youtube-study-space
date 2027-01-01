package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// meta にないキーは、訳が一部だけでよい言語でも、書き間違いとして止める。
func TestCheckUnknownKeys(t *testing.T) {
	meta := metaDataType{"common": {"sir": {"username: string"}, "work": {}}}
	for _, lang := range []string{"ja", "ko", "zh-Hant"} {
		t.Run(lang, func(t *testing.T) {
			require.NoError(t, checkUnknownKeys(meta, lang, localeData{"common": {"sir": "@{0} "}}))

			err := checkUnknownKeys(meta, lang, localeData{"common": {"sri": "@{0} ", "work": "x"}, "comon": {"sir": "@{0} "}})
			require.Error(t, err)
			assert.Equal(t, "unknown keys in locale "+lang+" (not in meta): [comon], common.sri", err.Error())
		})
	}
}

// 訳がなくてよいのは zh-Hant だけ。訳があれば、どの言語でも差し込みの数と番号を調べる。
func TestCheckTranslation(t *testing.T) {
	key := orderedKey{namespace: "common", key: "sir"}
	require.NoError(t, checkTranslation("zh-Hant", key, "", 2))
	require.ErrorContains(t, checkTranslation("ko", key, "", 2), "missing translation for locale ko: common.sir")
	for _, lang := range []string{"ko", "zh-Hant"} {
		require.NoError(t, checkTranslation(lang, key, "{1} {0}", 2))
		require.ErrorContains(t, checkTranslation(lang, key, "{0}", 2), "placeholder mismatch in "+lang)
		require.ErrorContains(t, checkTranslation(lang, key, "{1}", 2), "invalid placeholder sequence in "+lang)
	}
}
