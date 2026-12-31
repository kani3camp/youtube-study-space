package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheck_AcceptsValidMenu(t *testing.T) {
	dir := newRepo(t, baseItems())

	got := check(t, dir)

	assert.Equal(t, exitOK, got.code, got.stderr)
	assert.Contains(t, got.stdout, "検査に通りました（3品、販売中 2品）")
}

// 3.2 の表のうち、menu.toml と images/ だけで決まるものは、1つずつ「どの品の・何が・どう直すか」を出して落ちる。
func TestCheck_RejectsEachViolation(t *testing.T) {
	longJa := strings.Repeat("あ", maxJapaneseNameRunes+1)
	tests := []struct {
		name   string
		mutate func(items []testItem) []testItem
		want   []string // すべて含まれること
	}{
		{
			"番号の重複", func(i []testItem) []testItem { i[1].number = 1; return i },
			[]string{`品 "sample-cake"（1番）`, "重複", "最後の番号の次"},
		},
		{
			"番号の抜け", func(i []testItem) []testItem { i[2].number = 4; return i },
			[]string{"番号が続いていません（2 の次が 4 です）", "on_sale = false"},
		},
		{"番号が1から始まらない", func(i []testItem) []testItem {
			for k := range i {
				i[k].number++
			}
			return i
		}, []string{"1 から始まっていません", "最小の番号が 2"}},
		{
			"番号が0以下", func(i []testItem) []testItem { i[0].number = 0; return i },
			[]string{`品 "sample-tea"（0番）`, "1以上"},
		},
		{
			"番号がない", func(i []testItem) []testItem { i[0].omitNumber = true; return i },
			[]string{`品 "sample-tea"`, "number がありません"},
		},
		{
			"code の重複", func(i []testItem) []testItem { i[1].code = "sample-tea"; return i },
			[]string{`品 "sample-tea"（2番）`, "code が 1 番目の品と重複"},
		},
		{
			"code に大文字", func(i []testItem) []testItem { i[0].code = "sample-Tea"; return i },
			[]string{`品 "sample-Tea"`, "半角の小文字・数字・ハイフン"},
		},
		{
			"code に下線", func(i []testItem) []testItem { i[0].code = "sample_tea"; return i },
			[]string{`品 "sample_tea"`, "半角の小文字・数字・ハイフン"},
		},
		{
			"名前が空", func(i []testItem) []testItem { i[0].ko = ""; return i },
			[]string{`品 "sample-tea"（1番）`, "names.ko がありません", "4言語"},
		},
		{
			"名前の前後に空白", func(i []testItem) []testItem { i[0].en = " Sample Tea"; return i },
			[]string{`品 "sample-tea"（1番）`, "names.en", "前後に空白や改行"},
		},
		{
			"名前の前後に改行", func(i []testItem) []testItem { i[0].zh += "\n"; return i },
			[]string{`品 "sample-tea"（1番）`, "names.zh-Hant", "前後に空白や改行"},
		},
		{
			"同じ言語の名前が同じ（終了した品とも）", func(i []testItem) []testItem { i[2].en = i[0].en; return i },
			[]string{`品 "sample-soup"（3番）`, "names.en", `品 "sample-tea" と同じ`},
		},
		{
			"日本語名が長すぎる", func(i []testItem) []testItem { i[0].ja = longJa; return i },
			[]string{`品 "sample-tea"（1番）`, "21 文字", "20 文字以内"},
		},
		{
			"on_sale がない", func(i []testItem) []testItem { i[0].omitOnSale = true; return i },
			[]string{`品 "sample-tea"（1番）`, "on_sale がありません"},
		},
		{
			"image がない", func(i []testItem) []testItem { i[0].image = ""; return i },
			[]string{`品 "sample-tea"（1番）`, "image がありません"},
		},
		{
			"image の書き方が違う", func(i []testItem) []testItem { i[2].image = "../outside.svg"; return i },
			[]string{`品 "sample-soup"（3番）`, "書き方が正しくありません"},
		},
		{
			"image が svg でない", func(i []testItem) []testItem { i[2].image = "soup.png"; return i },
			[]string{`品 "sample-soup"（3番）`, "書き方が正しくありません"},
		},
		{
			"season の書き方", func(i []testItem) []testItem { i[0].season = "Winter!"; return i },
			[]string{`品 "sample-tea"（1番）`, "season"},
		},
		{
			"見本と本物が混ざる", func(i []testItem) []testItem { i[0].code = "real-tea"; return i },
			[]string{"見本の品", "混ざっています"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := newRepo(t, tc.mutate(baseItems()))

			got := check(t, dir)

			require.Equal(t, exitCheckNG, got.code, got.stderr)
			for _, w := range tc.want {
				assert.Contains(t, got.stderr, w)
			}
		})
	}
}

func TestCheck_RejectsUnknownLocaleAndUnknownKeys(t *testing.T) {
	t.Run("知らない言語の名前", func(t *testing.T) {
		dir := newRepo(t, baseItems())
		raw, err := os.ReadFile(filepath.Join(dir, menuFileName))
		require.NoError(t, err)
		writeFile(t, filepath.Join(dir, menuFileName), strings.Replace(string(raw), "[item.names]\n", "[item.names]\nfr = \"Thé\"\n", 1))

		got := check(t, dir)

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, `知らない言語 "fr"`)
	})
	t.Run("書き間違えた項目名", func(t *testing.T) {
		dir := newRepo(t, baseItems())
		raw, err := os.ReadFile(filepath.Join(dir, menuFileName))
		require.NoError(t, err)
		writeFile(t, filepath.Join(dir, menuFileName), strings.Replace(string(raw), "on_sale", "on_sal", 1))

		got := check(t, dir)

		require.Equal(t, exitUsageErr, got.code, got.stderr)
		assert.Contains(t, got.stderr, "知らない項目")
		assert.Contains(t, got.stderr, "on_sal")
	})
	t.Run("番号が数字でない", func(t *testing.T) {
		dir := newRepo(t, baseItems())
		raw, err := os.ReadFile(filepath.Join(dir, menuFileName))
		require.NoError(t, err)
		writeFile(t, filepath.Join(dir, menuFileName), strings.Replace(string(raw), "number = 1", `number = "1"`, 1))

		got := check(t, dir)

		require.Equal(t, exitUsageErr, got.code, got.stderr)
		assert.Contains(t, got.stderr, "書き方が正しくありません")
	})
	t.Run("品が1つもない", func(t *testing.T) {
		dir := newRepo(t, nil)

		got := check(t, dir)

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, "品が1つもありません")
	})
}

func TestCheck_ImageFileProblems(t *testing.T) {
	t.Run("新しい画像のファイルがない", func(t *testing.T) {
		dir := newRepo(t, baseItems())
		require.NoError(t, os.Remove(filepath.Join(dir, "images/sample-tea.svg")))

		got := check(t, dir)

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, `品 "sample-tea"（1番）: 画像 images/sample-tea.svg がありません`)
	})
	t.Run("SVG として読めない", func(t *testing.T) {
		dir := newRepo(t, baseItems())
		writeFile(t, filepath.Join(dir, "images/sample-tea.svg"), "<svg><g></svg>")

		got := check(t, dir)

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, `品 "sample-tea"（1番）: 画像 images/sample-tea.svg: XML として読めません`)
	})
	t.Run("シンボリックリンク", func(t *testing.T) {
		dir := newRepo(t, baseItems())
		target := filepath.Join(t.TempDir(), "outside.svg")
		writeFile(t, target, validSVG)
		require.NoError(t, os.Remove(filepath.Join(dir, "images/sample-tea.svg")))
		require.NoError(t, os.Symlink(target, filepath.Join(dir, "images/sample-tea.svg")))

		got := check(t, dir)

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, "通常のファイルではありません")
	})
	t.Run("300KB 超", func(t *testing.T) {
		dir := newRepo(t, baseItems())
		big := strings.Replace(validSVG, "</svg>", "<!--"+strings.Repeat("x", maxSVGBytes)+"--></svg>", 1)
		writeFile(t, filepath.Join(dir, "images/sample-tea.svg"), big)

		got := check(t, dir)

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, "上限")
	})
}

func TestCheck_JapaneseNameOverNineRunesWarnsButPasses(t *testing.T) {
	items := baseItems()
	items[0].ja = strings.Repeat("あ", warnJapaneseNameRunes+1)
	dir := newRepo(t, items)

	got := check(t, dir)

	assert.Equal(t, exitOK, got.code, got.stderr)
	assert.Contains(t, got.stderr, `警告: 品 "sample-tea"（1番）`)
}

func TestCheck_ShowsAllProblemsAtOnce(t *testing.T) {
	items := baseItems()
	items[0].ko = ""
	items[1].code = "Bad"
	dir := newRepo(t, items)

	got := check(t, dir)

	require.Equal(t, exitCheckNG, got.code)
	assert.Contains(t, got.stderr, "names.ko")
	assert.Contains(t, got.stderr, `品 "Bad"`)
	assert.Contains(t, got.stderr, "前の版では 2 番だった品が消え")
	assert.Contains(t, got.stderr, "（4 件）")
}

// 前の版（正本の main）にある番号と code の組は、変更・削除・使い回しのどれでも落ちる。
func TestCheck_RejectsChangedReleasedPairs(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(items []testItem) []testItem
		want   []string
	}{
		{"番号の付け替え（入れ替え）", func(i []testItem) []testItem {
			i[0].number, i[1].number = 2, 1
			return i
		}, []string{`品 "sample-tea"（1番）`, "1 番だった品の番号が、2 番に変わっています", "1 番に戻して"}},
		{"番号の変更", func(i []testItem) []testItem {
			i[2].number = 9
			return i
		}, []string{`品 "sample-soup"（3番）`, "9 番に変わっています"}},
		{"code の変更", func(i []testItem) []testItem {
			i[1].code = "sample-cake2"
			return i
		}, []string{`品 "sample-cake"（2番）`, "前の版では 2 番だった品が消え", "別の品 \"sample-cake2\"", "使い回せません"}},
		{"品の削除（末尾）", func(i []testItem) []testItem {
			return i[:2]
		}, []string{`品 "sample-soup"（3番）`, "前の版にある品が、消えています", "on_sale = false"}},
		{"品の削除（途中）と番号の詰め直し", func(i []testItem) []testItem {
			i[2].number = 2
			return append(i[:1], i[2])
		}, []string{`品 "sample-cake"（2番）`, "別の品 \"sample-soup\"", "使い回せません"}},
		{"削除した番号に新しい品を入れる（使い回し）", func(i []testItem) []testItem {
			i[2] = testItem{code: "sample-new", number: 3, onSale: true, image: "sample-new.svg", ja: "見本の新作", en: "Sample New", ko: "샘플 신작", zh: "範例新品"}
			return i
		}, []string{`品 "sample-soup"（3番）`, "別の品 \"sample-new\"", "使い回せません"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			prev := newRepo(t, baseItems())
			cur := newRepo(t, tc.mutate(baseItems()))

			got := check(t, cur, "--prev", prev)

			require.Equal(t, exitCheckNG, got.code, got.stderr)
			for _, w := range tc.want {
				assert.Contains(t, got.stderr, w)
			}
		})
	}
}

func TestCheck_RejectsChangedOrDeletedReleasedImage(t *testing.T) {
	t.Run("中身の変更", func(t *testing.T) {
		prev := newRepo(t, baseItems())
		cur := newRepo(t, baseItems())
		writeFile(t, filepath.Join(cur, "images/sample-tea.svg"), strings.Replace(validSVG, "r=\"40\"", "r=\"41\"", 1))

		got := check(t, cur, "--prev", prev)

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, "images/sample-tea.svg: 前の版から中身が変わっています")
		assert.Contains(t, got.stderr, "別の名前")
	})
	t.Run("削除", func(t *testing.T) {
		prev := newRepo(t, baseItems())
		cur := newRepo(t, baseItems())
		items := baseItems()
		items[0].image = "images/sample-tea2.svg"
		writeRepo(t, cur, items)
		require.NoError(t, os.Remove(filepath.Join(cur, "images/sample-tea.svg")))

		got := check(t, cur, "--prev", prev)

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, "images/sample-tea.svg: 前の版にあった画像が消えています")
	})
}

// 追加・止める・戻す・絵の差し替え（別名で足す）は、組が変わらないので通る。
func TestCheck_AcceptsAllowedChangesFromPrevious(t *testing.T) {
	prev := newRepo(t, baseItems())

	items := baseItems()
	items[1].onSale = false                    // 止める
	items[2].onSale = true                     // 戻す
	items[0].image = "images/sample-tea-2.svg" // 絵は別名で足す（前の画像は残る）
	items = append(items, testItem{
		code: "sample-herb-tea", number: 4, onSale: true, season: "winter", image: "images/sample-herb-tea.svg",
		ja: "見本のハーブ茶", en: "Sample Herb Tea", ko: "샘플 허브티", zh: "範例花草茶",
	})
	cur := newRepo(t, items)
	writeFile(t, filepath.Join(cur, "images/sample-tea.svg"), validSVG) // 前の版の画像を残す

	got := check(t, cur, "--prev", prev)

	assert.Equal(t, exitOK, got.code, got.stderr)
	assert.NotContains(t, got.stderr, "注意:")
}

func TestCheck_UnreadablePreviousIsAnErrorNotASkip(t *testing.T) {
	got := check(t, newRepo(t, baseItems()), "--prev", t.TempDir())

	assert.Equal(t, exitUsageErr, got.code)
	assert.Contains(t, got.stderr, "前の版を読めません")
}
