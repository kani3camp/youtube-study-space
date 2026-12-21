// Package wordsreader は、NG ワードの Google スプレッドシートを読む。
//
// NOTE: 返すエラーと Problem に、NG ワードの中身を入れない。オーナーへの通知とログにそのまま使われる。
// 正規表現のコンパイルのエラーはパターンを含むため、包んで返さない。
package wordsreader

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/api/option"
	"google.golang.org/api/sheets/v4"
)

const (
	firstRow = 2 // 1行目は見出し
	lastRow  = 999
)

// List は、1枚のシートの有効な正規表現。
type List struct {
	Chat    []string // 発言に適用する（有効な行すべて）
	Channel []string // そのうち、チャンネル名にも適用する
}

func (l List) equal(other List) bool {
	return slices.Equal(l.Chat, other.Chat) && slices.Equal(l.Channel, other.Channel)
}

// Words は、1回の読み取りの結果。
type Words struct {
	Block        List
	Notification List
	// Problems は、使えない行。Block と Notification には含まれない。
	Problems []Problem
}

// Equal は、有効な正規表現が順序も含めて同じかを返す。Problems は比べない。
func (w Words) Equal(other Words) bool {
	return w.Block.equal(other.Block) && w.Notification.equal(other.Notification)
}

// Problem は、シートの直すべき箇所。
type Problem struct {
	SheetPrefix string // シート名の先頭
	Row         int    // 0 なら、行ではなくシート自体の問題
	Detail      string
}

func (p Problem) String() string {
	if p.Row == 0 {
		return fmt.Sprintf("シート「%s」: %s", p.SheetPrefix, p.Detail)
	}
	return fmt.Sprintf("シート「%s」の%d行目: %s", p.SheetPrefix, p.Row, p.Detail)
}

type SpreadsheetReader struct {
	client                  *sheets.Service
	spreadsheetID           string
	blockSheetPrefix        string
	notificationSheetPrefix string
}

// NewSpreadsheetReader は、名前が blockSheetPrefix と notificationSheetPrefix で始まるシートを読む SpreadsheetReader を作る。通信はしない。
func NewSpreadsheetReader(
	ctx context.Context,
	spreadsheetID string,
	blockSheetPrefix,
	notificationSheetPrefix string,
	clientOptions ...option.ClientOption,
) (*SpreadsheetReader, error) {
	service, err := sheets.NewService(ctx, clientOptions...)
	if err != nil {
		return nil, fmt.Errorf("in sheets.NewService: %w", err)
	}
	return &SpreadsheetReader{
		client:                  service,
		spreadsheetID:           spreadsheetID,
		blockSheetPrefix:        blockSheetPrefix,
		notificationSheetPrefix: notificationSheetPrefix,
	}, nil
}

// Read は、2枚のシートを読み、全部の行を検査する。片方でも読めなければエラーを返す。
func (sr *SpreadsheetReader) Read(ctx context.Context) (Words, error) {
	ss, err := sr.client.Spreadsheets.Get(sr.spreadsheetID).Fields("sheets.properties.title").Context(ctx).Do()
	if err != nil {
		return Words{}, fmt.Errorf("in Spreadsheets.Get: %w", err)
	}

	var words Words
	var ranges []string
	prefixes := []string{sr.blockSheetPrefix, sr.notificationSheetPrefix}
	for _, prefix := range prefixes {
		var titles []string
		for _, sheet := range ss.Sheets {
			if sheet.Properties != nil && strings.HasPrefix(sheet.Properties.Title, prefix) {
				titles = append(titles, sheet.Properties.Title)
			}
		}
		if len(titles) == 0 {
			return Words{}, fmt.Errorf("no sheet whose name starts with %q", prefix)
		}
		// シートを複製すると、複製の名前も同じ文字で始まる。古い複製へ黙って切り替わらないよう、問題として扱う。
		if len(titles) > 1 {
			words.Problems = append(words.Problems, Problem{SheetPrefix: prefix, Detail: fmt.Sprintf("この文字で始まるシートが%d枚あります。不要なシートを消すか、名前の先頭を変えて1枚にしてください", len(titles))})
		}
		// 空白や記号を含む名前でも範囲として読めるよう、引用符で囲む。
		title := strings.ReplaceAll(titles[len(titles)-1], "'", "''")
		ranges = append(ranges, fmt.Sprintf("'%s'!A%d:C%d", title, firstRow, lastRow))
	}

	// 1回の要求で両方を読み、片方だけが新しい組み合わせにならないようにする。
	resp, err := sr.client.Spreadsheets.Values.BatchGet(sr.spreadsheetID).Ranges(ranges...).Context(ctx).Do()
	if err != nil {
		return Words{}, fmt.Errorf("in Spreadsheets.Values.BatchGet: %w", err)
	}
	if len(resp.ValueRanges) != len(ranges) {
		return Words{}, fmt.Errorf("got %d sheets, want %d", len(resp.ValueRanges), len(ranges))
	}
	for i, list := range []*List{&words.Block, &words.Notification} {
		if resp.ValueRanges[i] == nil {
			return Words{}, fmt.Errorf("sheet %q is missing in the response", prefixes[i])
		}
		var problems []Problem
		*list, problems = parseRows(prefixes[i], resp.ValueRanges[i].Values)
		words.Problems = append(words.Problems, problems...)
	}
	return words, nil
}

// parseRows は「A: 有効, B: 正規表現, C: チャンネル名にも適用」の行を読む。
// B が空の行と、A が FALSE の行は、使わない行として中身を検査しない。
func parseRows(sheetPrefix string, rows [][]any) (List, []Problem) {
	var list List
	var problems []Problem
	for i, row := range rows {
		add := func(detail string) {
			problems = append(problems, Problem{SheetPrefix: sheetPrefix, Row: firstRow + i, Detail: detail})
		}
		// API は、行の末尾の空のセルを省いて返す。
		cell := func(column int) any {
			if column < len(row) {
				return row[column]
			}
			return ""
		}

		if cell(1) == "" {
			continue
		}
		enabled, ok := parseBool(cell(0))
		if !ok {
			add("A列（有効）が TRUE / FALSE ではありません")
			continue
		}
		if !enabled {
			continue
		}
		pattern, ok := cell(1).(string)
		if !ok {
			add("B列（正規表現）が文字列ではありません")
			continue
		}
		applyToChannel, ok := parseBool(cell(2))
		if !ok {
			add("C列（チャンネル名にも適用）が TRUE / FALSE ではありません")
			continue
		}
		compiled, err := regexp.Compile(pattern)
		if err != nil {
			add("B列の正規表現が壊れています")
			continue
		}
		// `foo|` のような書き間違いは、正しい正規表現だが全部の発言に一致し、全員をブロックしてしまう。
		if compiled.MatchString("") {
			add("B列の正規表現が空の文にも一致します（全部の発言に一致するおそれがあります）")
			continue
		}

		list.Chat = append(list.Chat, pattern)
		if applyToChannel {
			list.Channel = append(list.Channel, pattern)
		}
	}
	return list, problems
}

func parseBool(value any) (result, ok bool) {
	s, isString := value.(string)
	if !isString {
		return false, false
	}
	result, err := strconv.ParseBool(s)
	return result, err == nil
}
