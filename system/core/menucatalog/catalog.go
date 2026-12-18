// Package menucatalog は、公開 URL に置かれた注文メニューの一覧（menu.json）を読む。
//
// 一覧は全体を受け入れるか全体を捨てるかのどちらかで、一部の品だけを飛ばして使うことはない。
// 番号と「販売中／終了」は一覧に書かれた値をそのまま使い、並び順から計算しない。
// 配信画面（TypeScript）も同じ規則で読むため、受け入れ条件は testdata/menu-catalog-golden.json に
// 事例として固定し、両言語のテストが同じファイルを読む。
package menucatalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

const (
	// SchemaVersion は、このパッケージが読める一覧の schemaVersion。
	SchemaVersion = 1
	// MaxBodyBytes は、受け入れる一覧の大きさの上限（1MiB）。これを超える応答は捨てる。
	MaxBodyBytes = 1 << 20
)

// ErrInvalid は、取得できた内容を一覧として受け入れられなかったことを表す。
// 理由には品の名前や code を含めない（ログと通知に載せても安全にするため）。
var ErrInvalid = errors.New("menu catalog is invalid")

// Item は一覧の1品。Name は日本語名。
type Item struct {
	Number int
	Code   string
	Name   string
	OnSale bool
}

// Catalog は受け入れた一覧。作成後は変更しない。
type Catalog struct {
	items  map[int]Item
	onSale int
}

type rawCatalog struct {
	SchemaVersion int       `json:"schemaVersion"`
	Items         []rawItem `json:"items"`
}

type rawItem struct {
	Number int    `json:"number"`
	Code   string `json:"code"`
	Names  struct {
		Ja string `json:"ja"`
	} `json:"names"`
	Image  string `json:"image"`
	OnSale *bool  `json:"onSale"`
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Parse は一覧の本文を検査して Catalog にする。1つでも条件を満たさなければ全体を捨てる。
// 知らない項目は無視する。
func Parse(body []byte) (*Catalog, error) {
	if len(body) > MaxBodyBytes {
		return nil, invalid("body is larger than %d bytes", MaxBodyBytes)
	}
	var raw rawCatalog
	if err := json.Unmarshal(body, &raw); err != nil {
		// err のメッセージには本文の一部が入りうるため、理由には使わない。
		return nil, invalid("body is not a valid catalog JSON")
	}
	if err := rejectCaseVariantKeys(body); err != nil {
		return nil, err
	}
	if raw.SchemaVersion != SchemaVersion {
		return nil, invalid("schemaVersion must be %d", SchemaVersion)
	}
	// 終了した品も一覧に残すため、items が空なのは品が消えている（壊れている）状態である。
	if len(raw.Items) == 0 {
		return nil, invalid("items is empty")
	}

	catalog := &Catalog{items: make(map[int]Item, len(raw.Items))}
	codes := make(map[string]struct{}, len(raw.Items))
	for i, item := range raw.Items {
		if item.Number < 1 {
			return nil, invalid("items[%d].number must be 1 or more", i)
		}
		if _, dup := catalog.items[item.Number]; dup {
			return nil, invalid("items[%d].number is duplicated", i)
		}
		if strings.TrimSpace(item.Code) == "" {
			return nil, invalid("items[%d].code is empty", i)
		}
		if _, dup := codes[item.Code]; dup {
			return nil, invalid("items[%d].code is duplicated", i)
		}
		if strings.TrimSpace(item.Names.Ja) == "" {
			return nil, invalid("items[%d].names.ja is empty", i)
		}
		if !isHTTPSSVG(item.Image) {
			return nil, invalid("items[%d].image must be an https .svg URL", i)
		}
		if item.OnSale == nil {
			return nil, invalid("items[%d].onSale is missing", i)
		}
		codes[item.Code] = struct{}{}
		catalog.items[item.Number] = Item{Number: item.Number, Code: item.Code, Name: item.Names.Ja, OnSale: *item.OnSale}
		if *item.OnSale {
			catalog.onSale++
		}
	}
	return catalog, nil
}

// 読む項目の名前。encoding/json は大文字・小文字を区別せずに項目を当てはめるが、
// 配信画面（TypeScript）は名前どおりにしか読まない。
var (
	catalogKeys = []string{"schemaVersion", "items"}
	itemKeys    = []string{"number", "code", "names", "image", "onSale"}
	namesKeys   = []string{"ja"}
)

// rejectCaseVariantKeys は、読む項目と大文字・小文字だけが違う名前の項目があれば一覧を拒否する。
//
// encoding/json は {"number":3,"Number":5} を5番として読み、{"Number":5} だけでも5番として読む。
// 名前どおりに読む配信画面とは番号や販売状況が食い違い、別の品を指しうるため、どちらの読み方でも
// 結果が変わる一覧は受け入れない。body は JSON として正しいことを確かめた後に渡す。
func rejectCaseVariantKeys(body []byte) error {
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil {
		return nil // 最上位がオブジェクトでなければ、ほかの検査が拒否する
	}
	if err := checkKeys(top, catalogKeys, "catalog"); err != nil {
		return err
	}
	var items []json.RawMessage
	if json.Unmarshal(top["items"], &items) != nil {
		return nil
	}
	for i, rawItem := range items {
		var item map[string]json.RawMessage
		if json.Unmarshal(rawItem, &item) != nil {
			continue
		}
		where := fmt.Sprintf("items[%d]", i)
		if err := checkKeys(item, itemKeys, where); err != nil {
			return err
		}
		var names map[string]json.RawMessage
		if json.Unmarshal(item["names"], &names) != nil {
			continue
		}
		if err := checkKeys(names, namesKeys, where+".names"); err != nil {
			return err
		}
	}
	return nil
}

func checkKeys(object map[string]json.RawMessage, known []string, where string) error {
	for key := range object {
		for _, want := range known {
			if key != want && strings.EqualFold(key, want) {
				// 項目の名前は知らないものかもしれないので、理由には読む側の名前だけを出す。
				return invalid("%s has a key that differs from %q only in case", where, want)
			}
		}
	}
	return nil
}

func isHTTPSSVG(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.Scheme == "https" && u.Host != "" && strings.HasSuffix(u.Path, ".svg")
}

// Lookup は番号の品を返す。一覧にない番号は ok が false。
// 終了した品も返す（OnSale が false）。
func (c *Catalog) Lookup(number int) (item Item, ok bool) {
	item, ok = c.items[number]
	return item, ok
}

// OnSaleCount は販売中の品数。0 件は正しい状態である。
func (c *Catalog) OnSaleCount() int {
	return c.onSale
}
