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
	"sort"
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

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// jsonObject は、JSON のオブジェクトを欄の名前ごとに分けたもの。
//
// 構造体へ直接読まずに、最上位・品・名前の3つの階層をこの形で読んでから欄ごとに読む。
// encoding/json は構造体へ読むとき、同じ欄の2回目を前の値に重ねて読み（オブジェクトや配列は前の中身を残し、
// null は前の値を残す）、欄の名前の大文字・小文字も区別しない。map へ読めば、同じ名前の欄は後ろの値だけが残り、
// 配信画面（TypeScript）の JSON.parse と同じになる。名前は完全に一致するものだけを読む。
type jsonObject map[string]json.RawMessage

// readObject は raw を JSON のオブジェクトとして読む。オブジェクトでなければ ok が false（null も含む）。
func readObject(raw json.RawMessage) (object jsonObject, ok bool) {
	if json.Unmarshal(raw, &object) != nil || object == nil {
		return nil, false
	}
	return object, true
}

// read は欄 key を dst に読む。欄がない・null・型が違うときは false。
// エラーには本文の一部が入りうるため、呼び出し側は理由に使わない。
func (o jsonObject) read(key string, dst any) bool {
	raw, ok := o[key]
	if !ok || string(raw) == "null" {
		return false
	}
	return json.Unmarshal(raw, dst) == nil
}

// Parse は一覧の本文を検査して Catalog にする。1つでも条件を満たさなければ全体を捨てる。
// 知らない項目は無視する。
func Parse(body []byte) (*Catalog, error) {
	if len(body) > MaxBodyBytes {
		return nil, invalid("body is larger than %d bytes", MaxBodyBytes)
	}
	// 本文全体が1つの JSON の値であること（後ろの余計な文字がないこと）は、ここで確かめる。
	top, ok := readObject(body)
	if !ok {
		return nil, invalid("body is not a valid catalog JSON")
	}
	if err := checkKeys(top, catalogKeys, "catalog"); err != nil {
		return nil, err
	}
	var version int
	if !top.read("schemaVersion", &version) || version != SchemaVersion {
		return nil, invalid("schemaVersion must be %d", SchemaVersion)
	}
	var rawItems []json.RawMessage
	top.read("items", &rawItems)
	// 終了した品も一覧に残すため、items が空なのは品が消えている（壊れている）状態である。
	if len(rawItems) == 0 {
		return nil, invalid("items is empty")
	}

	catalog := &Catalog{items: make(map[int]Item, len(rawItems))}
	codes := make(map[string]struct{}, len(rawItems))
	for i, rawItem := range rawItems {
		item, err := parseItem(i, rawItem)
		if err != nil {
			return nil, err
		}
		if _, dup := catalog.items[item.Number]; dup {
			return nil, invalid("items[%d].number is duplicated", i)
		}
		if _, dup := codes[item.Code]; dup {
			return nil, invalid("items[%d].code is duplicated", i)
		}
		codes[item.Code] = struct{}{}
		catalog.items[item.Number] = item
		if item.OnSale {
			catalog.onSale++
		}
	}
	return catalog, nil
}

func parseItem(i int, raw json.RawMessage) (Item, error) {
	object, ok := readObject(raw)
	if !ok {
		return Item{}, invalid("items[%d] is not an object", i)
	}
	where := fmt.Sprintf("items[%d]", i)
	if err := checkKeys(object, itemKeys, where); err != nil {
		return Item{}, err
	}
	var item Item
	if !object.read("number", &item.Number) || item.Number < 1 {
		return Item{}, invalid("items[%d].number must be 1 or more", i)
	}
	if !object.read("code", &item.Code) || strings.TrimSpace(item.Code) == "" {
		return Item{}, invalid("items[%d].code is empty", i)
	}
	names, _ := readObject(object["names"])
	if err := checkKeys(names, namesKeys, where+".names"); err != nil {
		return Item{}, err
	}
	if !names.read("ja", &item.Name) || strings.TrimSpace(item.Name) == "" {
		return Item{}, invalid("items[%d].names.ja is empty", i)
	}
	var image string
	if !object.read("image", &image) || !isHTTPSSVG(image) {
		return Item{}, invalid("items[%d].image must be an https .svg URL", i)
	}
	if !object.read("onSale", &item.OnSale) {
		return Item{}, invalid("items[%d].onSale is missing", i)
	}
	return item, nil
}

// 読む欄の名前。配信画面と同じく、名前が完全に一致する欄だけを読む。
var (
	catalogKeys = []string{"schemaVersion", "items"}
	itemKeys    = []string{"number", "code", "names", "image", "onSale"}
	namesKeys   = []string{"ja"}
)

// checkKeys は、読む欄と大文字・小文字だけが違う名前の欄があれば一覧を拒否する。
//
// encoding/json の構造体への読み方では {"number":3,"Number":5} が5番になるなど、大文字・小文字を区別しない
// 読み方と区別する読み方で番号や販売状況が変わり、別の品を指しうる。どちらの読み方でも結果が変わる一覧は
// 受け入れず、配信画面も同じ一覧を拒否する。比べ方は strings.EqualFold（ſ と K も英字とみなす）。
func checkKeys(object jsonObject, known []string, where string) error {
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

// isHTTPSSVG は、https の URL で、パスが .svg で終わるかを返す。
// 生の空白・制御文字・バックスラッシュは、Go の url.Parse と WHATWG の URL（配信画面）で読み方が分かれるので、
// どこにあっても拒否する。% 記号で表した空白（%20）は受け入れる。
func isHTTPSSVG(raw string) bool {
	if strings.ContainsFunc(raw, func(r rune) bool { return r <= 0x20 || r == 0x7f || r == '\\' }) {
		return false
	}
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

// Items は終了した品も含めた全品を、番号の昇順で返す。返した配列を変更しても一覧は変わらない。
// 番号と code の組を照合する道具（system/cmd/menu-master）が、公開中の一覧を読むために使う。
func (c *Catalog) Items() []Item {
	items := make([]Item, 0, len(c.items))
	for _, item := range c.items {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Number < items[j].Number })
	return items
}

// OnSaleCount は販売中の品数。0 件は正しい状態である。
func (c *Catalog) OnSaleCount() int {
	return c.onSale
}
