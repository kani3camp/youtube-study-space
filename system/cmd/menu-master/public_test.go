package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakePublic は、公開側（一覧と画像）を再現する TLS のテストサーバー。読み取りだけを受け付ける。
type fakePublic struct {
	server  *httptest.Server
	handler map[string]func(w http.ResponseWriter)
	mu      sync.Mutex
	methods []string
}

func newFakePublic(t *testing.T) *fakePublic {
	t.Helper()
	f := &fakePublic{handler: map[string]func(w http.ResponseWriter){}}
	f.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.methods = append(f.methods, r.Method)
		f.mu.Unlock()
		if h, ok := f.handler[r.URL.Path]; ok {
			h(w)
			return
		}
		w.WriteHeader(http.StatusForbidden) // 今のバケットは、ないファイルも 403
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakePublic) base() string       { return f.server.URL + "/menu" }
func (f *fakePublic) catalogURL() string { return f.server.URL + "/menu/menu.json" }

func (f *fakePublic) serve(path, contentType, body string) {
	f.handler[path] = func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", contentType)
		io.WriteString(w, body) //nolint:errcheck // テストサーバーの書き込みの失敗は、クライアント側の失敗として現れる。
	}
}

// serveImages は、一覧が指す画像（images/ と取り込み分）を、正しい種類で配る。
func (f *fakePublic) serveImages() {
	for _, name := range []string{"images/sample-tea.svg", "images/sample-cake.svg", "sample-soup.svg"} {
		f.serve("/menu/"+name, "image/svg+xml", validSVG)
	}
}

func (f *fakePublic) verify(t *testing.T, dir string, extra ...string) runResult {
	t.Helper()
	args := append([]string{"verify-public", "--dir", dir, "--catalog-url", f.catalogURL()}, extra...)
	return runApp(t, nil, f.server.Client(), args...)
}

// publishedBody は、品と番号を指定して、公開中の一覧の本文を作る（Bot が読む形）。
func publishedBody(t *testing.T, items []testItem) string {
	t.Helper()
	dir := newRepo(t, items)
	require.Equal(t, exitOK, build(t, dir, "--prev", newRepo(t, items)).code)
	return string(readPublish(t, dir))
}

// newBuiltRepo は、与えた品の publish/menu.json まで作ったフォルダを返す。前の版には、同じ品がある版を渡す。
func newBuiltRepo(t *testing.T, f *fakePublic, items []testItem) string {
	t.Helper()
	dir := newRepo(t, items)
	got := runApp(t, nil, nil, "build", "--dir", dir, "--prev", newRepo(t, items), "--image-base-url", f.base())
	require.Equal(t, exitOK, got.code, got.stderr)
	return dir
}

func TestVerifyPublic_AcceptsListThatKeepsPublishedPairs(t *testing.T) {
	f := newFakePublic(t)
	old := baseItems()[:2]
	f.serve("/menu/menu.json", "application/json", publishedBody(t, old))
	f.serveImages()
	next := append(baseItems(), testItem{code: "sample-herb-tea", number: 4, onSale: true, image: "sample-herb-tea.svg", ja: "見本のハーブ茶", en: "Sample Herb Tea", ko: "샘플 허브티", zh: "範例花草茶"})
	dir := newBuiltRepo(t, f, next)
	f.serve("/menu/sample-herb-tea.svg", "image/svg+xml", validSVG)

	got := f.verify(t, dir, "--images")

	require.Equal(t, exitOK, got.code, got.stderr)
	assert.Contains(t, got.stdout, "照合に通りました")
	assert.Contains(t, got.stdout, "内容が違います（反映の前なら正常です）")
	assert.Contains(t, got.stdout, "すべて取得でき")
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.methods {
		assert.Equal(t, http.MethodGet, m, "公開側には GET しか送らない")
	}
}

func TestVerifyPublic_ReportsMatchAfterPublishing(t *testing.T) {
	f := newFakePublic(t)
	dir := newBuiltRepo(t, f, baseItems())
	f.serve("/menu/menu.json", "application/json", string(readPublish(t, dir)))

	got := f.verify(t, dir)

	require.Equal(t, exitOK, got.code, got.stderr)
	assert.Contains(t, got.stdout, "publish/menu.json とバイト単位で同じ内容です")
}

func TestVerifyPublic_RejectsChangedOrRemovedPublishedPairs(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(items []testItem) []testItem
		want   []string
	}{
		{
			"番号の変更", func(i []testItem) []testItem {
				i[2].number = 4
				i[1].number = 3
				i[0].number = 2
				i = append(i, testItem{code: "sample-new", number: 1, onSale: true, image: "n.svg", ja: "見本の新作", en: "N", ko: "n", zh: "新"})
				return i
			},
			[]string{`品 "sample-tea"（1番）`, "公開中の一覧では 1 番だった品の番号が"},
		},
		{
			"品の削除", func(i []testItem) []testItem { return i[:2] },
			[]string{`品 "sample-soup"（3番）`, "公開中の一覧にある品が、消えています"},
		},
		{"使い回し", func(i []testItem) []testItem {
			i[2] = testItem{code: "sample-new", number: 3, onSale: true, image: "n.svg", ja: "見本の新作", en: "Sample New", ko: "n", zh: "新"}
			return i
		}, []string{`品 "sample-soup"（3番）`, "別の品 \"sample-new\"", "使い回せません"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakePublic(t)
			f.serve("/menu/menu.json", "application/json", publishedBody(t, baseItems()))
			dir := newBuiltRepo(t, f, tc.mutate(baseItems()))

			got := f.verify(t, dir)

			require.Equal(t, exitCheckNG, got.code, got.stderr)
			for _, w := range tc.want {
				assert.Contains(t, got.stderr, w)
			}
		})
	}
}

func TestVerifyPublic_PublishedListProblems(t *testing.T) {
	tests := []struct {
		name    string
		handler func(f *fakePublic)
		want    string
	}{
		{"取得できない（403）", func(f *fakePublic) {}, "HTTP 403"},
		{"壊れた JSON", func(f *fakePublic) { f.serve("/menu/menu.json", "application/json", "{") }, "Bot が受け入れない形"},
		{"items が空", func(f *fakePublic) { f.serve("/menu/menu.json", "application/json", `{"schemaVersion":1,"items":[]}`) }, "Bot が受け入れない形"},
		{"リダイレクトは追わない", func(f *fakePublic) {
			f.handler["/menu/menu.json"] = func(w http.ResponseWriter) {
				w.Header().Set("Location", "https://other.invalid/menu.json")
				w.WriteHeader(http.StatusFound)
			}
		}, "HTTP 302"},
		{"大きすぎる", func(f *fakePublic) {
			f.serve("/menu/menu.json", "application/json", strings.Repeat(" ", 1<<20+1))
		}, "を超えています"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakePublic(t)
			dir := newBuiltRepo(t, f, baseItems())
			tc.handler(f)

			got := f.verify(t, dir)

			require.Equal(t, exitCheckNG, got.code, got.stderr)
			assert.Contains(t, got.stderr, tc.want)
		})
	}
}

func TestVerifyPublic_ImageProblems(t *testing.T) {
	tests := []struct {
		name    string
		handler func(f *fakePublic)
		want    []string
	}{
		{
			"画像がない", func(f *fakePublic) { delete(f.handler, "/menu/images/sample-cake.svg") },
			[]string{`品 "sample-cake"（2番）`, "sample-cake.svg を取得できません（HTTP 403）"},
		},
		{
			"種類が違う", func(f *fakePublic) { f.serve("/menu/images/sample-cake.svg", "text/plain", validSVG) },
			[]string{`品 "sample-cake"（2番）`, "image/svg+xml ではありません"},
		},
		{"中身にスクリプト", func(f *fakePublic) {
			f.serve("/menu/sample-soup.svg", "image/svg+xml", strings.Replace(validSVG, "<g ", `<script>alert(1)</script><g `, 1))
		}, []string{`品 "sample-soup"（3番）`, "使えない要素 <script>"}},
		{
			"中身が SVG でない", func(f *fakePublic) { f.serve("/menu/images/sample-tea.svg", "image/svg+xml", "<html></html>") },
			[]string{`品 "sample-tea"（1番）`, "<svg> ではありません"},
		},
		{"大きすぎる", func(f *fakePublic) {
			f.serve("/menu/images/sample-tea.svg", "image/svg+xml", strings.Repeat(" ", maxSVGBytes+1))
		}, []string{`品 "sample-tea"（1番）`, "を超えています"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakePublic(t)
			f.serve("/menu/menu.json", "application/json", publishedBody(t, baseItems()))
			f.serveImages()
			dir := newBuiltRepo(t, f, baseItems())
			tc.handler(f)

			got := f.verify(t, dir, "--images")

			require.Equal(t, exitCheckNG, got.code, got.stderr)
			for _, w := range tc.want {
				assert.Contains(t, got.stderr, w)
			}
			assert.NotContains(t, got.stderr, f.server.URL, "URL をエラーに出さない")
		})
	}
}

func TestVerifyPublic_ImagesAreOnlyFetchedWhenAsked(t *testing.T) {
	f := newFakePublic(t)
	f.serve("/menu/menu.json", "application/json", publishedBody(t, baseItems()))
	dir := newBuiltRepo(t, f, baseItems()) // 画像は配らない

	assert.Equal(t, exitOK, f.verify(t, dir).code)
	assert.Equal(t, exitCheckNG, f.verify(t, dir, "--images").code)
}

func TestVerifyPublic_Usage(t *testing.T) {
	t.Run("URL がない", func(t *testing.T) {
		dir := newRepo(t, baseItems())
		require.Equal(t, exitOK, build(t, dir).code)

		got := runApp(t, nil, nil, "verify-public", "--dir", dir)

		require.Equal(t, exitUsageErr, got.code)
		assert.Contains(t, got.stderr, envCatalogURL)
	})
	t.Run("環境変数の URL", func(t *testing.T) {
		f := newFakePublic(t)
		dir := newBuiltRepo(t, f, baseItems())
		f.serve("/menu/menu.json", "application/json", string(readPublish(t, dir)))

		got := runApp(t, map[string]string{envCatalogURL: f.catalogURL()}, f.server.Client(), "verify-public", "--dir", dir)

		assert.Equal(t, exitOK, got.code, got.stderr)
	})
	t.Run("build していない", func(t *testing.T) {
		f := newFakePublic(t)

		got := f.verify(t, newRepo(t, baseItems()))

		require.Equal(t, exitUsageErr, got.code)
		assert.Contains(t, got.stderr, "menu-master build")
	})
	t.Run("http の URL は使わない", func(t *testing.T) {
		dir := newRepo(t, baseItems())
		require.Equal(t, exitOK, build(t, dir).code)

		got := runApp(t, nil, nil, "verify-public", "--dir", dir, "--catalog-url", "http://example.com/menu.json")

		require.Equal(t, exitCheckNG, got.code)
		assert.Contains(t, got.stderr, "https の URL ではありません")
	})
}
