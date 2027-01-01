package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/menucatalog"
)

// ---- 最初の一覧（--initial）: 番号は、今の Bot と配信画面と同じ ----

// swappedInitialItems は、1番と2番を入れ替えた最初の一覧。番号の連番と重複だけを見ると正しい。
func swappedInitialItems() []testItem {
	items := initialItems()
	items[0].number, items[1].number = items[1].number, items[0].number
	return items
}

func TestInitial_RejectsNumbersThatDifferFromTheCodeOrder(t *testing.T) {
	want := []string{
		`品 "sample-cake"（2番）: 最初の一覧では 1 番のはずです`, "number を 1 にしてください",
		`品 "sample-soup"（1番）: 最初の一覧では 2 番のはずです`, "number を 2 にしてください",
	}
	assertRejected := func(t *testing.T, got runResult) {
		t.Helper()
		require.Equal(t, exitCheckNG, got.code, got.stderr)
		for _, w := range want {
			assert.Contains(t, got.stderr, w)
		}
		assert.NotContains(t, got.stderr, `品 "sample-tea"`, "合っている品は出さない")
		assert.Contains(t, got.stderr, "（2 件）")
	}

	t.Run("check", func(t *testing.T) {
		assertRejected(t, check(t, newRepo(t, swappedInitialItems()), "--initial"))
	})
	t.Run("build は menu.json を書かない", func(t *testing.T) {
		dir := newRepo(t, swappedInitialItems())

		assertRejected(t, build(t, dir, "--initial"))

		_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(publishRelPath)))
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
	t.Run("verify-public は、公開側へ送る前に落とす", func(t *testing.T) {
		assertRejected(t, verifyInitialWithoutRequest(t, swappedInitialItems()))
	})
	t.Run("--prev のときは、番号が code の順でなくてよい", func(t *testing.T) {
		assert.Equal(t, exitOK, check(t, newRepo(t, swappedInitialItems()), "--prev", newRepo(t, swappedInitialItems())).code)
	})
}

func TestInitial_RejectsItemsThatAreNotOnSale(t *testing.T) {
	items := initialItems()
	items[1].onSale = false
	const want = `品 "sample-soup"（2番）: 販売中ではありません`

	for name, run := range map[string]func(t *testing.T) runResult{
		"check":         func(t *testing.T) runResult { return check(t, newRepo(t, items), "--initial") },
		"build":         func(t *testing.T) runResult { return build(t, newRepo(t, items), "--initial") },
		"verify-public": func(t *testing.T) runResult { return verifyInitialWithoutRequest(t, items) },
	} {
		t.Run(name, func(t *testing.T) {
			got := run(t)

			require.Equal(t, exitCheckNG, got.code, got.stderr)
			assert.Contains(t, got.stderr, want)
			assert.Contains(t, got.stderr, "（1 件）")
		})
	}
}

// verifyInitialWithoutRequest は、publish/menu.json まで作ったあとの verify-public --initial の結果を返す。
// 公開側へ1度でも送ったら失敗にする。
func verifyInitialWithoutRequest(t *testing.T, items []testItem) runResult {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(server.Close)
	dir := newRepo(t, items)
	require.Equal(t, exitOK, build(t, dir, "--prev", newRepo(t, items)).code)

	got := runApp(t, nil, server.Client(), "verify-public", "--dir", dir, "--catalog-url", server.URL+"/menu.json", "--initial")

	assert.Zero(t, requests.Load(), "公開側へ送る前に落とす")
	return got
}

// Bot と配信画面のテストが「片方だけ切り替わっても同じ品か、注文なし」を確かめている一覧は、
// この道具が最初の一覧として通し、次の版としても通すものと同じである。
func TestInitial_AcceptsTheCatalogUsedByTheSwitchoverTests(t *testing.T) {
	raw, err := os.ReadFile("../../core/menucatalog/testdata/menu-first-import-golden.json")
	require.NoError(t, err)
	var golden struct {
		Catalogs []struct {
			Name string          `json:"name"`
			Body json.RawMessage `json:"body"`
		} `json:"catalogs"`
	}
	require.NoError(t, json.Unmarshal(raw, &golden))
	require.Len(t, golden.Catalogs, 2)

	previous := []string{"--initial"}
	for _, tc := range golden.Catalogs {
		catalog, err := menucatalog.Parse(tc.Body)
		require.NoError(t, err)
		var items []testItem
		for _, item := range catalog.Items() {
			items = append(items, testItem{
				code: item.Code, number: item.Number, onSale: item.OnSale, image: item.Code + ".svg",
				ja: item.Name, en: "en " + item.Name, ko: "ko " + item.Name, zh: "zh " + item.Name,
			})
		}
		dir := newRepo(t, items)

		got := build(t, dir, previous...)

		require.Equal(t, exitOK, got.code, "%s: %s", tc.Name, got.stderr)
		built, err := menucatalog.Parse(readPublish(t, dir))
		require.NoError(t, err)
		assert.Equal(t, catalog.Items(), built.Items(), tc.Name)
		previous = []string{"--prev", dir}
	}
}

// ---- 発売前の品は、公開する一覧に入れない ----

func TestCheck_NewItemMustBeOnSale(t *testing.T) {
	withNewItem := func(onSale bool) []testItem {
		return append(baseItems(), testItem{
			code: "sample-herb-tea", number: 4, onSale: onSale, image: "images/sample-herb-tea.svg",
			ja: "見本のハーブ茶", en: "Sample Herb Tea", ko: "샘플 허브티", zh: "範例花草茶",
		})
	}

	t.Run("前の版にない品が販売中でなければ、menu.json を書かない", func(t *testing.T) {
		dir := newRepo(t, withNewItem(false))

		got := build(t, dir, "--prev", newRepo(t, baseItems()))

		require.Equal(t, exitCheckNG, got.code, got.stderr)
		assert.Contains(t, got.stderr, `品 "sample-herb-tea"（4番）: 前の版にない新しい品が on_sale = false です`)
		assert.NotContains(t, got.stderr, `品 "sample-soup"`, "前の版からある終了した品は落とさない")
		assert.Contains(t, got.stderr, "（1 件）")
		_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(publishRelPath)))
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
	t.Run("販売中なら足せる", func(t *testing.T) {
		assert.Equal(t, exitOK, check(t, newRepo(t, withNewItem(true)), "--prev", newRepo(t, baseItems())).code)
	})
	t.Run("公開したあとに終了した品は、終了のまま残せる", func(t *testing.T) {
		ended := newRepo(t, withNewItem(false))

		require.Equal(t, exitOK, build(t, ended, "--prev", newRepo(t, withNewItem(true))).code, "終了する版")
		assert.Contains(t, string(readPublish(t, ended)), `"sample-herb-tea"`, "終了した品も一覧に残る")
		assert.Equal(t, exitOK, check(t, newRepo(t, withNewItem(false)), "--prev", ended).code, "その次の版")
	})
}

// check はもともと何も書かないので、「menu.json は書いていません」は build のときだけ伝える。
func TestFailedBuildSaysMenuJSONWasNotWritten(t *testing.T) {
	const notWritten = "menu.json は書いていません"
	dir := newRepo(t, swappedInitialItems())

	assert.Contains(t, build(t, dir, "--initial").stderr, notWritten)
	assert.NotContains(t, check(t, dir, "--initial").stderr, notWritten)
}

// ---- 正本のブランチに入れたが、公開していない品 ----

func newItem(code string, number int, onSale bool) testItem {
	return testItem{
		code: code, number: number, onSale: onSale, image: "images/" + code + ".svg",
		ja: "見本 " + code, en: "en " + code, ko: "ko " + code, zh: "zh " + code,
	}
}

func TestVerifyPublic_ItemMissingFromThePublishedListMustBeOnSale(t *testing.T) {
	withNew := func(onSale bool) []testItem { return append(baseItems(), newItem("sample-new", 4, onSale)) }
	const want = `品 "sample-new"（4番）: 公開中の一覧にない品が on_sale = false です`

	for _, tt := range []struct {
		name            string
		published, next []testItem
		reject          bool
	}{
		{"公開していない品の終了は落ちる", baseItems(), withNew(false), true},
		{"公開していない品の発売は通る", baseItems(), withNew(true), false},
		{"公開した品の終了は通る", withNew(true), withNew(false), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakePublic(t)
			f.serve("/menu/menu.json", "application/json", publishedBody(t, tt.published))
			// 前の版（正本のブランチ）には販売中として入っているので、build は通る。
			dir := newRepo(t, tt.next)
			require.Equal(t, exitOK, build(t, dir, "--prev", newRepo(t, withNew(true))).code)

			got := f.verify(t, dir)

			if !tt.reject {
				assert.Equal(t, exitOK, got.code, got.stderr)
				return
			}
			require.Equal(t, exitCheckNG, got.code, got.stderr)
			assert.Contains(t, got.stderr, want)
			assert.Contains(t, got.stderr, "公開中の版のコミットを --prev に指定して")
			assert.Contains(t, got.stderr, "（1 件）", "公開済みの終了した品は落とさない")
		})
	}
}

// README の「公開しなかった品を取りやめる」の手順が、build と verify-public の両方を通る。
func TestWithdrawingAnUnpublishedItem(t *testing.T) {
	setup := func(t *testing.T, published string) *fakePublic {
		f := newFakePublic(t)
		f.serve("/menu/menu.json", "application/json", published)
		return f
	}

	t.Run("公開中の版と比べれば、消して公開できる", func(t *testing.T) {
		f := setup(t, publishedBody(t, baseItems()))
		latest := newRepo(t, append(baseItems(), newItem("sample-new", 4, true)))
		dir := newRepo(t, baseItems())

		got := build(t, dir, "--prev", latest)
		require.Equal(t, exitCheckNG, got.code, "正本のブランチの最新と比べると落ちる")
		assert.Contains(t, got.stderr, "消えています")

		got = build(t, dir, "--prev", newRepo(t, baseItems()))
		require.Equal(t, exitOK, got.code, got.stderr)
		got = f.verify(t, dir)
		assert.Equal(t, exitOK, got.code, got.stderr)
	})
	t.Run("後ろの品も公開していなければ、番号を詰めて公開できる", func(t *testing.T) {
		f := setup(t, publishedBody(t, baseItems()))
		dir := newRepo(t, append(baseItems(), newItem("sample-later", 4, true))) // 正本のブランチでは5番。4番の sample-new を消して詰めた

		got := build(t, dir, "--prev", newRepo(t, baseItems()))
		require.Equal(t, exitOK, got.code, got.stderr)
		got = f.verify(t, dir)
		assert.Equal(t, exitOK, got.code, got.stderr)
	})
	t.Run("後ろの品が公開済みなら、消すことも詰めることもできず、販売中として出せば通る", func(t *testing.T) {
		latest := append(baseItems(), newItem("sample-new", 4, true), newItem("sample-later", 5, true))
		// 番号に抜けのある一覧は build では作れないので、正本のブランチの一覧から4番を手で除いたものを公開中とする。
		var published catalogFile
		require.NoError(t, json.Unmarshal([]byte(publishedBody(t, latest)), &published))
		published.Items = append(published.Items[:3:3], published.Items[4])
		raw, err := json.Marshal(published)
		require.NoError(t, err)
		f := setup(t, string(raw))
		prev := newRepo(t, latest)

		removed := build(t, newRepo(t, append(baseItems(), newItem("sample-later", 5, true))), "--prev", prev)
		require.Equal(t, exitCheckNG, removed.code)
		assert.Contains(t, removed.stderr, "番号が続いていません")

		renumbered := newRepo(t, append(baseItems(), newItem("sample-later", 4, true)))
		require.Equal(t, exitOK, build(t, renumbered, "--prev", newRepo(t, baseItems())).code)
		got := f.verify(t, renumbered)
		require.Equal(t, exitCheckNG, got.code)
		assert.Contains(t, got.stderr, "公開中の一覧では 5 番だった品の番号が")

		onSale := newRepo(t, latest)
		require.Equal(t, exitOK, build(t, onSale, "--prev", prev).code)
		got = f.verify(t, onSale)
		assert.Equal(t, exitOK, got.code, got.stderr)
	})
}
