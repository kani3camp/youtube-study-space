package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---- 前の版の指定 ----

func TestCheck_RequiresExactlyOneOfPrevAndInitial(t *testing.T) {
	dir := newRepo(t, baseItems())
	prev := newRepo(t, baseItems())

	for _, command := range []string{"check", "build"} {
		t.Run(command+": どちらも無い", func(t *testing.T) {
			got := runApp(t, nil, nil, command, "--dir", dir, "--image-base-url", testImageBase)

			require.Equal(t, exitUsageErr, got.code, got.stderr)
			assert.Contains(t, got.stderr, "--prev")
			assert.Contains(t, got.stderr, "--initial")
			_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(publishRelPath)))
			assert.ErrorIs(t, err, os.ErrNotExist, "menu.json を書かない")
		})
		t.Run(command+": 両方", func(t *testing.T) {
			got := runApp(t, nil, nil, command, "--dir", dir, "--image-base-url", testImageBase, "--prev", prev, "--initial")

			require.Equal(t, exitUsageErr, got.code, got.stderr)
		})
	}
	t.Run("--initial だけ", func(t *testing.T) {
		assert.Equal(t, exitOK, check(t, newRepo(t, initialItems()), "--initial").code)
	})
}

func TestCheck_RejectsEmptyOrInvalidPrevious(t *testing.T) {
	t.Run("前の版に品が1つもない", func(t *testing.T) {
		dir := newRepo(t, baseItems())
		prev := t.TempDir()
		writeFile(t, filepath.Join(prev, menuFileName), "")

		got := check(t, dir, "--prev", prev)

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, "前の版")
		assert.Contains(t, got.stderr, "品が1つもありません")
		assert.Contains(t, got.stderr, "--initial")
	})
	t.Run("前の版も番号と code を検査する", func(t *testing.T) {
		dir := newRepo(t, baseItems())
		prevItems := baseItems()
		prevItems[1].number = 1
		prevItems[2].code = "Bad_Code"
		prev := newRepo(t, prevItems)

		got := check(t, dir, "--prev", prev)

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, "前の版")
		assert.Contains(t, got.stderr, "重複")
		assert.Contains(t, got.stderr, "Bad_Code")
	})
	t.Run("前の版が別の品の一覧でも、使い回しは通さない", func(t *testing.T) {
		// 前の版を取りちがえて空に近いものを渡しても、通ってしまわない。
		dir := newRepo(t, baseItems())
		prev := t.TempDir()
		writeFile(t, filepath.Join(prev, menuFileName), "")

		assert.NotEqual(t, exitOK, build(t, dir, "--prev", prev).code)
		_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(publishRelPath)))
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
}

func TestCheck_RejectsPreviousThatIsTheSameFolder(t *testing.T) {
	dir := newRepo(t, baseItems())
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(dir, link))

	for name, prev := range map[string]string{"同じパス": dir, "シンボリックリンク経由": link, "相対の . つき": filepath.Join(dir, "images", "..")} {
		t.Run(name, func(t *testing.T) {
			got := check(t, dir, "--prev", prev)

			require.Equal(t, exitUsageErr, got.code, got.stderr)
			assert.Contains(t, got.stderr, "同じフォルダ")
		})
	}
}

// ---- images/ の読み取りは、フォルダの外へ出ない ----

func TestCheck_ImagesFolderThatPointsOutsideIsNotRead(t *testing.T) {
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "sample-tea.svg"), validSVG)
	writeFile(t, filepath.Join(outside, "sample-cake.svg"), validSVG)

	t.Run("今の版", func(t *testing.T) {
		dir := newRepo(t, baseItems())
		require.NoError(t, os.RemoveAll(filepath.Join(dir, "images")))
		require.NoError(t, os.Symlink(outside, filepath.Join(dir, "images")))

		got := check(t, dir)

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, "images")
	})
	t.Run("前の版", func(t *testing.T) {
		prev := newRepo(t, baseItems())
		require.NoError(t, os.RemoveAll(filepath.Join(prev, "images")))
		require.NoError(t, os.Symlink(outside, filepath.Join(prev, "images")))
		dir := newRepo(t, baseItems())

		got := check(t, dir, "--prev", prev)

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, "前の版")
		assert.Contains(t, got.stderr, "images")
	})
	t.Run("menu.toml がフォルダの外を指す", func(t *testing.T) {
		dir := t.TempDir()
		external := filepath.Join(t.TempDir(), "menu.toml")
		writeFile(t, external, tomlOf(baseItems()[2:]))
		require.NoError(t, os.Symlink(external, filepath.Join(dir, menuFileName)))

		got := check(t, dir)

		assert.NotEqual(t, exitOK, got.code, got.stderr)
	})
	t.Run("publish がフォルダの外を指していても、書き込まない", func(t *testing.T) {
		dir := newRepo(t, baseItems())
		outsidePublish := t.TempDir()
		require.NoError(t, os.Symlink(outsidePublish, filepath.Join(dir, "publish")))

		got := build(t, dir)

		assert.NotEqual(t, exitOK, got.code, got.stderr)
		entries, err := os.ReadDir(outsidePublish)
		require.NoError(t, err)
		assert.Empty(t, entries)
	})
}

// ---- verify-public ----

func TestVerifyPublic_ChecksPublishedListLocallyBeforeAnyRequest(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	t.Cleanup(server.Close)
	dir := newRepo(t, baseItems())
	require.Equal(t, exitOK, build(t, dir).code)
	path := filepath.Join(dir, filepath.FromSlash(publishRelPath))
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	// 手で直して、番号を重複させる。
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(raw), `"number": 2`, `"number": 1`, 1)), 0o644))

	got := runApp(t, nil, server.Client(), "verify-public", "--dir", dir, "--catalog-url", server.URL+"/menu.json")

	require.Equal(t, exitCheckNG, got.code, got.stderr)
	assert.Contains(t, got.stderr, "publish/menu.json")
	assert.Contains(t, got.stderr, "Bot が受け入れない形")
	assert.Zero(t, requests.Load(), "公開側へ送る前に落とす")
}

func TestVerifyPublic_ManagedImagesMustMatchTheRepositoryBytes(t *testing.T) {
	differentButValid := strings.Replace(validSVG, `r="40"`, `r="41"`, 1)
	setup := func(t *testing.T) (*fakePublic, string) {
		f := newFakePublic(t)
		f.serve("/menu/menu.json", "application/json", publishedBody(t, baseItems()))
		f.serveImages()
		return f, newBuiltRepo(t, f, baseItems())
	}

	t.Run("正本の images/ の画像が、別の正常な SVG に替わっている", func(t *testing.T) {
		f, dir := setup(t)
		f.serve("/menu/images/sample-tea.svg", "image/svg+xml", differentButValid)

		got := f.verify(t, dir, "--images")

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, `品 "sample-tea"（1番）`)
		assert.Contains(t, got.stderr, "正本の images/ の同じ画像と同じ内容ではありません")
	})
	t.Run("取り込んだ既存の画像は、形式の検査だけ（実物が正本にない）", func(t *testing.T) {
		f, dir := setup(t)
		f.serve("/menu/sample-soup.svg", "image/svg+xml", differentButValid)

		got := f.verify(t, dir, "--images")

		require.Equal(t, exitOK, got.code, got.stderr)
		assert.Contains(t, got.stdout, "正本とバイト単位で一致を確かめた画像: 2 枚")
		assert.Contains(t, got.stdout, "形式の検査だけの画像（取り込んだ既存画像。実物が正本にない）: 1 枚")
	})
	t.Run("一覧にあって menu.toml にない品", func(t *testing.T) {
		f, dir := setup(t)
		writeFile(t, filepath.Join(dir, menuFileName), tomlOf(baseItems()[:2]))

		got := f.verify(t, dir, "--images")

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, `品 "sample-soup"（3番）`)
		assert.Contains(t, got.stderr, "menu.toml にありません")
	})
}

func TestVerifyPublic_ExactRequiresIdenticalBytes(t *testing.T) {
	f := newFakePublic(t)
	dir := newBuiltRepo(t, f, baseItems())
	body := string(readPublish(t, dir))

	t.Run("同じ", func(t *testing.T) {
		f.serve("/menu/menu.json", "application/json", body)

		got := f.verify(t, dir, "--exact")

		assert.Equal(t, exitOK, got.code, got.stderr)
	})
	t.Run("違う（古い版が残っている）", func(t *testing.T) {
		f.serve("/menu/menu.json", "application/json", publishedBody(t, baseItems()[:2]))

		got := f.verify(t, dir, "--exact")

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, "publish/menu.json と同じ内容ではありません")
	})
	t.Run("--exact なしなら違っても通る", func(t *testing.T) {
		old := baseItems()
		old[1].onSale = false
		f.serve("/menu/menu.json", "application/json", publishedBody(t, old))

		assert.Equal(t, exitOK, f.verify(t, dir).code)
	})
	t.Run("--initial とは同時に使えない", func(t *testing.T) {
		assert.Equal(t, exitUsageErr, f.verify(t, dir, "--exact", "--initial").code)
	})
}

func TestVerifyPublic_InitialMeansNoPublishedListYet(t *testing.T) {
	f := newFakePublic(t)
	dir := newBuiltRepo(t, f, initialItems())

	t.Run("公開中の一覧が無ければ、最初の反映として通る", func(t *testing.T) {
		got := f.verify(t, dir, "--initial")

		require.Equal(t, exitOK, got.code, got.stderr)
		assert.Contains(t, got.stdout, "最初の反映として扱い")
		assert.Contains(t, got.stdout, "番号と code の組の照合はしていません")
		assert.Contains(t, got.stdout, "閲覧の権限がないときも 403")
	})
	t.Run("--initial なしでは、取得できないと落ちる", func(t *testing.T) {
		assert.Equal(t, exitCheckNG, f.verify(t, dir).code)
	})
	t.Run("一覧がすでにあれば、--initial は落ちる", func(t *testing.T) {
		f.serve("/menu/menu.json", "application/json", publishedBody(t, initialItems()))

		got := f.verify(t, dir, "--initial")

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, "すでに")
	})
}

func TestVerifyPublic_RejectsUserInfoInURL(t *testing.T) {
	dir := newRepo(t, baseItems())
	require.Equal(t, exitOK, build(t, dir).code)

	got := runApp(t, nil, nil, "verify-public", "--dir", dir, "--catalog-url", "https://user:secret@example.com/menu/menu.json")

	require.Equal(t, exitUsageErr, got.code, got.stderr)
	assert.Contains(t, got.stderr, "ユーザー情報")
	assert.NotContains(t, got.stderr, "secret")
	assert.NotContains(t, got.stdout, "secret")
}

func TestVerifyPublic_DiagnosticsNeverEchoURLs(t *testing.T) {
	f := newFakePublic(t)
	f.serve("/menu/menu.json", "application/json", publishedBody(t, baseItems()))
	f.serveImages()
	dir := newBuiltRepo(t, f, baseItems())
	parsed, err := url.Parse(f.server.URL)
	require.NoError(t, err)
	// 公開側がエラーの材料に URL を混ぜて返してくる場合（Content-Type と SVG の中身）。
	f.serve("/menu/images/sample-tea.svg", "text/plain; note="+f.server.URL+"/menu/images/sample-tea.svg", validSVG)
	f.serve("/menu/images/sample-cake.svg", "image/svg+xml",
		strings.Replace(validSVG, "<g ", `<use href="`+f.server.URL+`/menu/a.svg#p"/><g `, 1))
	f.serve("/menu/sample-soup.svg", "image/svg+xml",
		strings.Replace(validSVG, "<g ", `<g fill="url(`+f.server.URL+`/menu/a.svg#p)"/><g `, 1))

	got := f.verify(t, dir, "--images")

	require.Equal(t, exitCheckNG, got.code, got.stderr)
	assert.Contains(t, got.stderr, "image/svg+xml ではありません")
	for _, text := range []string{got.stderr, got.stdout} {
		assert.NotContains(t, text, f.server.URL)
		assert.NotContains(t, text, parsed.Host)
	}
}

func TestVerifyPublic_StopsAtTheOverallDeadline(t *testing.T) {
	previous := verifyDeadline
	verifyDeadline = 200 * time.Millisecond
	t.Cleanup(func() { verifyDeadline = previous })

	f := newFakePublic(t)
	dir := newBuiltRepo(t, f, baseItems())
	f.handler["/menu/menu.json"] = func(w http.ResponseWriter) { time.Sleep(2 * time.Second) }

	started := time.Now()
	got := f.verify(t, dir, "--images")

	require.Equal(t, exitCheckNG, got.code, got.stderr)
	assert.Contains(t, got.stderr, "全体の制限時間")
	assert.Less(t, time.Since(started), 1500*time.Millisecond, "個々の取得の上限（20秒）より前に、全体の期限で止まる")
}

// 同じ URL を指す品が複数あっても、取得は1回で、正本との照合は品ごとに行う。
func TestVerifyPublic_ByteComparisonRunsForEveryItemSharingAnImageURL(t *testing.T) {
	var fetches atomic.Int32
	f := newFakePublic(t)
	items := baseItems()
	items[1].image = items[0].image // 2品が同じ images/ の画像を指す
	dir := newRepo(t, items)
	got := runApp(t, nil, nil, "build", "--dir", dir, "--prev", newRepo(t, items), "--image-base-url", f.base())
	require.Equal(t, exitOK, got.code, got.stderr)
	f.serve("/menu/menu.json", "application/json", string(readPublish(t, dir)))
	f.handler["/menu/images/sample-tea.svg"] = func(w http.ResponseWriter) {
		fetches.Add(1)
		w.Header().Set("Content-Type", "image/svg+xml")
		io.WriteString(w, validSVG) //nolint:errcheck // テストサーバーの書き込みの失敗は、クライアント側の失敗として現れる。
	}
	f.serve("/menu/sample-soup.svg", "image/svg+xml", validSVG)

	t.Run("同じ内容なら通り、2品とも照合する", func(t *testing.T) {
		got := f.verify(t, dir, "--images")

		require.Equal(t, exitOK, got.code, got.stderr)
		assert.Contains(t, got.stdout, "正本とバイト単位で一致を確かめた画像: 2 枚")
		assert.EqualValues(t, 1, fetches.Load(), "取得は URL ごとに1回")
	})
	t.Run("2品目の正本だけが違えば、その品で落ちる", func(t *testing.T) {
		writeFile(t, filepath.Join(dir, "images/sample-tea.svg"), validSVG) // 1品目の正本は公開側と同じ
		// 2品目は同じファイルを指すので、正本を別の中身にはできない。代わりに公開側を替える。
		f.serve("/menu/images/sample-tea.svg", "image/svg+xml", strings.Replace(validSVG, `r="40"`, `r="41"`, 1))

		got := f.verify(t, dir, "--images")

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, `品 "sample-tea"（1番）`)
		assert.Contains(t, got.stderr, `品 "sample-cake"（2番）`, "同じ URL の2品目も照合する")
	})
}

// build に落ちたあとに古い publish/menu.json が残っていても、--exact は「公開できた」とは言わない。
func TestVerifyPublic_ExactRequiresPublishToMatchCurrentMenuToml(t *testing.T) {
	f := newFakePublic(t)
	dir := newBuiltRepo(t, f, baseItems())
	f.serve("/menu/menu.json", "application/json", string(readPublish(t, dir)))
	require.Equal(t, exitOK, f.verify(t, dir, "--exact").code, "build 直後は通る")

	items := baseItems()
	items[1].onSale = false
	writeRepo(t, dir, items) // menu.toml を直したが、build をしていない（または build が落ちた）

	got := f.verify(t, dir, "--exact")

	require.Equal(t, exitCheckNG, got.code, got.stderr)
	assert.Contains(t, got.stderr, "今の menu.toml から作られる内容と違います")
	assert.Contains(t, got.stderr, "先に menu-master build")
	assert.NotContains(t, got.stdout, "照合に通りました")

	require.Equal(t, exitOK, runApp(t, nil, nil, "build", "--dir", dir, "--prev", newRepo(t, baseItems()), "--image-base-url", f.base()).code)
	f.serve("/menu/menu.json", "application/json", string(readPublish(t, dir)))
	assert.Equal(t, exitOK, f.verify(t, dir, "--exact").code, "build し直して置けば通る")
}

// 画像が正本と違うときは、違ったものを先に出し、「一致を確かめた」には一致した枚数だけを数える。
func TestVerifyPublic_ImageMismatchIsListedBeforeTheMatchedCount(t *testing.T) {
	f := newFakePublic(t)
	f.serve("/menu/menu.json", "application/json", publishedBody(t, baseItems()))
	f.serveImages()
	dir := newBuiltRepo(t, f, baseItems())
	f.serve("/menu/images/sample-tea.svg", "image/svg+xml", strings.Replace(validSVG, `r="40"`, `r="41"`, 1))

	got := f.verify(t, dir, "--images")

	require.Equal(t, exitCheckNG, got.code, got.stderr)
	assert.Contains(t, got.stdout, "正本とバイト単位で一致を確かめた画像: 1 枚", "images/ の2枚のうち、一致した1枚だけ")
	mismatch := strings.Index(got.combined, "同じ内容ではありません")
	matched := strings.Index(got.combined, "一致を確かめた画像")
	require.True(t, mismatch >= 0 && matched >= 0)
	assert.Less(t, mismatch, matched, "違ったものを先に出す")
}
