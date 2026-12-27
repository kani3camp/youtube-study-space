package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// このパッケージのテストは、架空の品と example.com だけを使う。

const testImageBase = "https://example.com/menu"

const validSVG = `<?xml version="1.0" encoding="utf-8"?>
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
  <defs><linearGradient id="g"><stop offset="0" style="stop-color:#fff"/><stop offset="1" stop-color="#000"/></linearGradient></defs>
  <g style="fill:url(#g);"><circle cx="50" cy="50" r="40"/></g>
</svg>`

type testItem struct {
	code           string
	number         int
	onSale         bool
	image          string
	ja, en, ko, zh string
	season         string
	omitOnSale     bool
	omitNumber     bool
}

func (it testItem) toml() string {
	var b strings.Builder
	b.WriteString("[[item]]\n")
	fmt.Fprintf(&b, "code = %q\n", it.code)
	if !it.omitNumber {
		fmt.Fprintf(&b, "number = %d\n", it.number)
	}
	if !it.omitOnSale {
		fmt.Fprintf(&b, "on_sale = %t\n", it.onSale)
	}
	fmt.Fprintf(&b, "image = %q\n", it.image)
	if it.season != "" {
		fmt.Fprintf(&b, "season = %q\n", it.season)
	}
	b.WriteString("[item.names]\n")
	fmt.Fprintf(&b, "ja = %q\nen = %q\nko = %q\nzh-Hant = %q\n\n", it.ja, it.en, it.ko, it.zh)
	return b.String()
}

// baseItems は、公開が始まったあとの一覧の見本。番号は code の順と関係なく、終了した品もある。
// 最初の取り込み（--initial）には使えないので、そちらは initialItems を使う。
func baseItems() []testItem {
	return []testItem{
		{code: "sample-tea", number: 1, onSale: true, image: "images/sample-tea.svg", ja: "見本の紅茶", en: "Sample Tea", ko: "샘플 홍차", zh: "範例紅茶"},
		{code: "sample-cake", number: 2, onSale: true, image: "images/sample-cake.svg", ja: "見本のケーキ", en: "Sample Cake", ko: "샘플 케이크", zh: "範例蛋糕"},
		{code: "sample-soup", number: 3, onSale: false, image: "sample-soup.svg", ja: "見本のスープ", en: "Sample Soup", ko: "샘플 수프", zh: "範例湯"},
	}
}

// initialItems は、最初の取り込みの見本。番号は code の昇順の位置で、全品が販売中。
func initialItems() []testItem {
	items := baseItems()
	tea, cake, soup := items[0], items[1], items[2]
	cake.number, soup.number, tea.number = 1, 2, 3
	soup.onSale = true
	return []testItem{cake, soup, tea}
}

func tomlOf(items []testItem) string {
	var b strings.Builder
	for _, it := range items {
		b.WriteString(it.toml())
	}
	return b.String()
}

func writeFile(t *testing.T, path string, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
}

// newRepo は、与えた品の menu.toml と、images/ にある画像を validSVG で置いたフォルダを作る。
func newRepo(t *testing.T, items []testItem) string {
	t.Helper()
	dir := t.TempDir()
	writeRepo(t, dir, items)
	return dir
}

func writeRepo(t *testing.T, dir string, items []testItem) {
	t.Helper()
	writeFile(t, filepath.Join(dir, menuFileName), tomlOf(items))
	for _, it := range items {
		if strings.HasPrefix(it.image, imagesDirName+"/") {
			writeFile(t, filepath.Join(dir, filepath.FromSlash(it.image)), validSVG)
		}
	}
}

type runResult struct {
	code           int
	stdout, stderr string
	combined       string // 出力された順（標準出力と標準エラーを合わせたもの）
}

func runApp(t *testing.T, env map[string]string, client *http.Client, args ...string) runResult {
	t.Helper()
	var stdout, stderr, combined bytes.Buffer
	a := &app{
		stdout:     io.MultiWriter(&stdout, &combined),
		stderr:     io.MultiWriter(&stderr, &combined),
		getenv:     func(k string) string { return env[k] },
		httpClient: client,
	}
	code := a.run(context.Background(), args)
	return runResult{code: code, stdout: stdout.String(), stderr: stderr.String(), combined: combined.String()}
}

// withPrevious は、--prev も --initial も無い呼び出しに、baseItems を前の版として足す（前の版の指定は必須のため）。
func withPrevious(t *testing.T, extra []string) []string {
	t.Helper()
	for _, arg := range extra {
		if arg == "--prev" || arg == "--initial" {
			return extra
		}
	}
	return append([]string{"--prev", newRepo(t, baseItems())}, extra...)
}

func check(t *testing.T, dir string, extra ...string) runResult {
	t.Helper()
	return runApp(t, nil, nil, append([]string{"check", "--dir", dir}, withPrevious(t, extra)...)...)
}

func build(t *testing.T, dir string, extra ...string) runResult {
	t.Helper()
	return runApp(t, nil, nil, append([]string{"build", "--dir", dir, "--image-base-url", testImageBase}, withPrevious(t, extra)...)...)
}

func readPublish(t *testing.T, dir string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(publishRelPath)))
	require.NoError(t, err)
	return body
}
