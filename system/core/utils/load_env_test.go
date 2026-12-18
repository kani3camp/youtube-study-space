package utils

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const syntheticSecret = "synthetic-secret-value-0123456789"

// writeEnvFile は、閉じていない引用符を持つ（書き方の誤りの）.env を作る。誤った行には、合成の秘密の値が入っている。
func writeInvalidEnvFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".env")
	require.NoError(t, os.WriteFile(path, []byte("API_TOKEN=\""+syntheticSecret+"\nOTHER=value\n"), 0o600))
	return path
}

// .env の書き方に誤りがあるとき、エラーにも panic の値にも、読んでいた行の内容（秘密の値）を含めない。
func TestEnvLoadingDoesNotExposeFileContents(t *testing.T) {
	path := writeInvalidEnvFile(t)

	err := TryLoadEnv(path)

	require.ErrorIs(t, err, ErrEnvFileUnreadable)
	assert.NotContains(t, err.Error(), syntheticSecret)
	assert.NotContains(t, err.Error(), "API_TOKEN")

	recovered := func() (value any) {
		defer func() { value = recover() }()
		LoadEnv(path)
		return nil
	}()
	panicErr, ok := recovered.(error)
	require.True(t, ok, "LoadEnv は従来どおり panic する")
	assert.NotContains(t, panicErr.Error(), syntheticSecret)
}

func TestTryLoadEnvDistinguishesMissingFile(t *testing.T) {
	err := TryLoadEnv(filepath.Join(t.TempDir(), "missing.env"))

	require.ErrorIs(t, err, ErrEnvFileNotFound)
}

func TestTryLoadEnvLoadsValidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	require.NoError(t, os.WriteFile(path, []byte("YSS_TEST_LOAD_ENV=loaded\n"), 0o600))
	t.Setenv("YSS_TEST_LOAD_ENV", "") // 後始末のため、先に登録する
	require.NoError(t, os.Unsetenv("YSS_TEST_LOAD_ENV"))

	require.NoError(t, TryLoadEnv(path))

	assert.Equal(t, "loaded", os.Getenv("YSS_TEST_LOAD_ENV"))
}
