package menucatalog

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type goldenLookup struct {
	Number int    `json:"number"`
	Want   string `json:"want"` // onSale / ended / notFound
	Code   string `json:"code"`
	Name   string `json:"name"`
}

type goldenCase struct {
	Name        string          `json:"name"`
	Body        json.RawMessage `json:"body"` // 文字列ならそのまま本文、それ以外は JSON として直列化した本文
	Accepted    bool            `json:"accepted"`
	OnSaleCount int             `json:"onSaleCount"`
	Lookups     []goldenLookup  `json:"lookups"`
}

func (c goldenCase) bodyBytes(t *testing.T) []byte {
	t.Helper()
	if bytes.HasPrefix(bytes.TrimSpace(c.Body), []byte(`"`)) {
		var text string
		require.NoError(t, json.Unmarshal(c.Body, &text))
		return []byte(text)
	}
	return c.Body
}

func lookupState(c *Catalog, number int) (state string, item Item) {
	item, ok := c.Lookup(number)
	switch {
	case !ok:
		return "notFound", item
	case item.OnSale:
		return "onSale", item
	default:
		return "ended", item
	}
}

// 同じファイルを配信画面（TypeScript）のテストでも読み、読み方をそろえる。
func TestParse_MatchesSharedGolden(t *testing.T) {
	raw, err := os.ReadFile("testdata/menu-catalog-golden.json")
	require.NoError(t, err)
	var cases []goldenCase
	require.NoError(t, json.Unmarshal(raw, &cases))
	require.NotEmpty(t, cases)

	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			catalog, err := Parse(tc.bodyBytes(t))
			if !tc.Accepted {
				require.ErrorIs(t, err, ErrInvalid)
				assert.Nil(t, catalog)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.OnSaleCount, catalog.OnSaleCount())
			for _, want := range tc.Lookups {
				state, item := lookupState(catalog, want.Number)
				assert.Equal(t, want.Want, state, "number=%d", want.Number)
				if want.Want != "notFound" {
					assert.Equal(t, want.Code, item.Code, "number=%d", want.Number)
					assert.Equal(t, want.Name, item.Name, "number=%d", want.Number)
				}
			}
		})
	}
}

func validBodyOfSize(t *testing.T, size int) []byte {
	t.Helper()
	// 末尾の空白で大きさだけを調整する。JSON としては正しいまま。
	body := []byte(`{"schemaVersion":1,"items":[{"number":1,"code":"sample-tea","names":{"ja":"見本の紅茶"},"image":"https://example.com/a.svg","onSale":true}]}`)
	require.LessOrEqual(t, len(body), size)
	return append(body, bytes.Repeat([]byte(" "), size-len(body))...)
}

func TestParse_BodySizeLimitIsOneMiB(t *testing.T) {
	_, err := Parse(validBodyOfSize(t, MaxBodyBytes))
	require.NoError(t, err, "ちょうど1MiBは受け入れる")

	_, err = Parse(validBodyOfSize(t, MaxBodyBytes+1))
	require.ErrorIs(t, err, ErrInvalid, "1MiBを超える本文は捨てる")
}

func TestParse_ReasonDoesNotEchoContent(t *testing.T) {
	_, err := Parse([]byte(`{"schemaVersion":1,"items":[{"number":1,"code":"secret-code","names":{"ja":"秘密の名前"},"image":"http://example.com/secret.svg","onSale":true}]}`))
	require.ErrorIs(t, err, ErrInvalid)
	assert.NotContains(t, err.Error(), "secret")
	assert.NotContains(t, err.Error(), "秘密")
}

func TestCatalog_ItemsReturnsAllItemsInNumberOrder(t *testing.T) {
	catalog, err := Parse([]byte(`{"schemaVersion":1,"items":[
		{"number":5,"code":"sample-soup","names":{"ja":"見本のスープ"},"image":"https://example.com/c.svg","onSale":true},
		{"number":2,"code":"sample-cake","names":{"ja":"見本のケーキ"},"image":"https://example.com/b.svg","onSale":false},
		{"number":1,"code":"sample-tea","names":{"ja":"見本の紅茶"},"image":"https://example.com/a.svg","onSale":true}]}`))
	require.NoError(t, err)

	items := catalog.Items()
	require.Len(t, items, 3)
	assert.Equal(t, []int{1, 2, 5}, []int{items[0].Number, items[1].Number, items[2].Number})
	assert.False(t, items[1].OnSale, "終了した品も返す")

	items[0].Code = "changed"
	got, _ := catalog.Lookup(1)
	assert.Equal(t, "sample-tea", got.Code, "返した配列を変えても一覧は変わらない")
}
