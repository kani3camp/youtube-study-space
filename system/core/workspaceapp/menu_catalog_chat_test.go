package workspaceapp

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/menucatalog"
)

// 注文の書き方によらず、一覧に明記された番号の品だけが届く。
// 偽の Firestore の menu は1品だけなので、一覧の番号を並び順や品数で解決していれば、この結果にならない。
func TestProcessMessage_OrderWithMenuCatalog(t *testing.T) {
	const ended, notFound = "2番の『見本のケーキ』は販売を終了しました🍽", "41番のメニューは見つかりません📋"
	for _, tt := range []struct {
		message  string
		wantCode string // 空なら、入室だけして注文は受け付けない
		want     string // 返信に含まれる文
	}{
		{"!in 数学 order 30", "sample-soup", "見本のスープの注文を受け付けました"},
		{"!in 数学 order-30", "sample-soup", "見本のスープの注文を受け付けました"},
		{"!in 数学 o- 30", "sample-soup", "見本のスープの注文を受け付けました"},
		{"!54数学　order=30", "sample-soup", "見本のスープの注文を受け付けました"},
		{"!in order-made order 1", "sample-tea", "見本の紅茶の注文を受け付けました"},
		{"!in 数学 order-2", "", ended},
		{"!54数学　order=41", "", notFound},
	} {
		t.Run(tt.message, func(t *testing.T) {
			runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
				h.app.menuCatalog = &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}

				h.say(t, viewerA, tt.message)

				require.Len(t, h.repo.entered, 1, "注文を受け付けられなくても入室する")
				assert.Equal(t, tt.wantCode, h.repo.entered[0].MenuCode)
				h.assertOrders(t, tt.wantCode)
				require.Len(t, h.posts, 1)
				assert.Contains(t, h.posts[0], tt.want)
			})
		})
	}
}

// AI の答えを待つ間に一覧が替わったら、入室するときの一覧で注文を決める。
func TestEntryTimeAI_OrderUsesTheMenuCatalogAtEntry(t *testing.T) {
	before, err := menucatalog.Parse([]byte(`{"schemaVersion":1,"items":[
{"number":2,"code":"sample-cake","names":{"ja":"見本のケーキ"},"image":"https://example.com/a/sample-cake.svg","onSale":true}]}`))
	require.NoError(t, err)
	runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
		source := &fakeMenuCatalogSource{catalog: before}
		h.app.menuCatalog = source
		h.say(t, viewerA, "!in 漢検 35分 order 2")
		require.Empty(t, h.entries())

		source.catalog = mustParseCatalog(t) // 2番が終了した一覧
		h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
		h.receiveResult(t)

		assert.Equal(t, []entry{{"A", "漢検", 35}}, h.entries())
		h.assertOrders(t, "")
		require.Len(t, h.posts, 1)
		assert.Contains(t, h.posts[0], "2番の『見本のケーキ』は販売を終了しました🍽")
	})
}

// 退室の時刻を過ぎた席への、受け付けられない注文の返信でも、続ける方法の案内を残す。
func TestProcessMessage_UnavailableOrderKeepsExitDueHint(t *testing.T) {
	runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
		h.app.menuCatalog = &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}
		h.say(t, viewerA, "!in 数学 min 60")
		time.Sleep(time.Hour + 20*time.Second)

		h.say(t, viewerA, "!in order 2")

		h.assertOrders(t, "")
		require.Len(t, h.posts, 2)
		assert.Regexp(t, `2番の『見本のケーキ』は販売を終了しました🍽.*まもなく自動で退室します。続けるなら !more$`, h.posts[1])
	})
}

// assertOrders は、注文履歴が wantCode の1件だけであることを確かめる。wantCode が空なら、1件もないことを確かめる。
func (h *entryTimeHarness) assertOrders(t *testing.T, wantCode string) {
	t.Helper()
	var codes []string
	for _, order := range h.repo.orders {
		codes = append(codes, order.MenuCode)
	}
	if wantCode == "" {
		assert.Empty(t, codes)
		return
	}
	assert.Equal(t, []string{wantCode}, codes)
}
