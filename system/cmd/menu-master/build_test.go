package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/menucatalog"
)

func TestBuild_WritesCatalogTheBotAccepts(t *testing.T) {
	items := baseItems()
	items[2].season = "winter" // season は menu.json に出さない
	dir := newRepo(t, items)

	got := build(t, dir)

	require.Equal(t, exitOK, got.code, got.stderr)
	body := readPublish(t, dir)
	catalog, err := menucatalog.Parse(body)
	require.NoError(t, err, "Bot が使う読み取りで、生成物をそのまま受け入れる")
	assert.Equal(t, 2, catalog.OnSaleCount())
	tea, ok := catalog.Lookup(1)
	require.True(t, ok)
	assert.Equal(t, menucatalog.Item{Number: 1, Code: "sample-tea", Name: "見本の紅茶", OnSale: true}, tea)
	soup, ok := catalog.Lookup(3)
	require.True(t, ok, "終了した品も一覧に残る")
	assert.False(t, soup.OnSale)
	assert.NotContains(t, string(body), "winter")
}

func TestBuild_OutputFormatIsFixed(t *testing.T) {
	dir := newRepo(t, baseItems()[:2])

	require.Equal(t, exitOK, build(t, dir, "--prev", newRepo(t, baseItems()[:2])).code)

	want := `{
  "schemaVersion": 1,
  "dataset": "sample",
  "items": [
    {
      "number": 1,
      "code": "sample-tea",
      "names": {
        "ja": "見本の紅茶",
        "en": "Sample Tea",
        "ko": "샘플 홍차",
        "zh-Hant": "範例紅茶"
      },
      "image": "https://example.com/menu/images/sample-tea.svg",
      "onSale": true
    },
    {
      "number": 2,
      "code": "sample-cake",
      "names": {
        "ja": "見本のケーキ",
        "en": "Sample Cake",
        "ko": "샘플 케이크",
        "zh-Hant": "範例蛋糕"
      },
      "image": "https://example.com/menu/images/sample-cake.svg",
      "onSale": true
    }
  ]
}
`
	assert.Equal(t, want, string(readPublish(t, dir)))
}

func TestBuild_SameInputGivesSameBytesRegardlessOfOrderInFile(t *testing.T) {
	first := newRepo(t, baseItems())
	reversed := baseItems()
	reversed[0], reversed[2] = reversed[2], reversed[0]
	second := newRepo(t, reversed)

	require.Equal(t, exitOK, build(t, first).code)
	require.Equal(t, exitOK, build(t, first).code, "2回目も同じ")
	firstBody := readPublish(t, first)
	require.Equal(t, exitOK, build(t, second).code)

	assert.Equal(t, firstBody, readPublish(t, second), "menu.toml での並びが違っても、番号順の同じ結果になる")
	assert.Equal(t, firstBody, readPublish(t, first))
}

func TestBuild_DoesNotWriteWhenCheckFails(t *testing.T) {
	t.Run("新しく作らない", func(t *testing.T) {
		items := baseItems()
		items[0].ko = ""
		dir := newRepo(t, items)

		got := build(t, dir)

		require.Equal(t, exitCheckNG, got.code)
		_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(publishRelPath)))
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
	t.Run("前の版との比較に落ちても、すでにある menu.json を変えない", func(t *testing.T) {
		prev := newRepo(t, baseItems())
		dir := newRepo(t, baseItems())
		require.Equal(t, exitOK, build(t, dir).code)
		before := readPublish(t, dir)
		items := baseItems()
		items[0].number, items[1].number = 2, 1
		writeRepo(t, dir, items)

		got := build(t, dir, "--prev", prev)

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Equal(t, before, readPublish(t, dir))
	})
}

func TestBuild_RequiresValidImageBaseURL(t *testing.T) {
	tests := map[string]string{
		"未指定":      "",
		"http":     "http://example.com/menu",
		"ユーザー情報つき": "https://user:pass@example.com/menu",
		"クエリつき":    "https://example.com/menu?x=1",
		"ホストなし":    "https:///menu",
	}
	for name, base := range tests {
		t.Run(name, func(t *testing.T) {
			dir := newRepo(t, initialItems())

			got := runApp(t, nil, nil, "build", "--dir", dir, "--initial", "--image-base-url", base)

			require.Equal(t, exitUsageErr, got.code, got.stderr)
			assert.Contains(t, got.stderr, "画像の URL の基準")
			_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(publishRelPath)))
			assert.ErrorIs(t, err, os.ErrNotExist)
		})
	}
}

func TestBuild_ReadsImageBaseURLFromEnvironment(t *testing.T) {
	dir := newRepo(t, initialItems())

	got := runApp(t, map[string]string{envImageBaseURL: testImageBase + "/"}, nil, "build", "--dir", dir, "--initial")

	require.Equal(t, exitOK, got.code, got.stderr)
	assert.Contains(t, string(readPublish(t, dir)), `"image": "https://example.com/menu/images/sample-tea.svg"`)
}

func TestCheck_ComparesPublishedFileWithWhatMenuTomlWouldBuild(t *testing.T) {
	dir := newRepo(t, baseItems())
	require.Equal(t, exitOK, build(t, dir).code)

	t.Run("一致していれば通る", func(t *testing.T) {
		got := check(t, dir, "--image-base-url", testImageBase)

		assert.Equal(t, exitOK, got.code, got.stderr)
	})
	t.Run("menu.toml を直して作り直していなければ落ちる", func(t *testing.T) {
		items := baseItems()
		items[1].onSale = false
		writeRepo(t, dir, items)

		got := check(t, dir, "--image-base-url", testImageBase)

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, "menu.toml の検査には通りました", "menu.toml の誤りではないことを先に伝える")
		assert.Contains(t, got.stderr, "build がまだ")
		assert.Contains(t, got.stderr, "publish/menu.json が、menu.toml から作った結果と違います")
		assert.NotContains(t, got.stderr, "検査に落ちました")
	})
	t.Run("手で書き換えても落ちる", func(t *testing.T) {
		writeRepo(t, dir, baseItems())
		require.Equal(t, exitOK, build(t, dir).code)
		body := readPublish(t, dir)
		writeFile(t, filepath.Join(dir, filepath.FromSlash(publishRelPath)), string(body)+" ")

		got := check(t, dir, "--image-base-url", testImageBase)

		assert.Equal(t, exitCheckNG, got.code, got.stderr)
	})
	t.Run("URL の基準がなければ、比べられないので落ちる", func(t *testing.T) {
		got := check(t, dir)

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, "画像の URL の基準")
	})
}

func TestUsage(t *testing.T) {
	assert.Equal(t, exitUsageErr, runApp(t, nil, nil).code)
	assert.Equal(t, exitUsageErr, runApp(t, nil, nil, "deploy").code)
	assert.Equal(t, exitUsageErr, runApp(t, nil, nil, "check", "extra").code)
}
