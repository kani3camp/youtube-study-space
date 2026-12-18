package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"app.modules/core/menucatalog"
)

const (
	menuFileName   = "menu.toml"
	publishRelPath = "publish/menu.json"
	imagesDirName  = "images"

	// maxJapaneseNameRunes を超える日本語名は落とす。warnJapaneseNameRunes を超えると警告する（画面で「…」になる）。
	maxJapaneseNameRunes  = 20
	warnJapaneseNameRunes = 9

	datasetReal   = "real"
	datasetSample = "sample"
	// sampleCodePrefix で始まる code は見本の品。見本と本物は混ぜない（サイトの検査と同じ規則）。
	sampleCodePrefix = "sample-"
)

// nameLocales は、すべての品が持たなければならない名前の言語（並びは menu.json の出力順）。
var nameLocales = []string{"ja", "en", "ko", "zh-Hant"}

var (
	codePattern      = regexp.MustCompile(`^[a-z0-9-]+$`)
	legacyImageName  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*\.svg$`)
	newImagePath     = regexp.MustCompile(`^images/[A-Za-z0-9][A-Za-z0-9._-]*\.svg$`)
	seasonPattern    = regexp.MustCompile(`^[a-z0-9-]+$`)
	errMenuFileEmpty = errors.New("品が1つもありません")
)

// menuItem は menu.toml の [[item]] 1つ。
type menuItem struct {
	Code   string            `toml:"code"`
	Number *int              `toml:"number"`
	OnSale *bool             `toml:"on_sale"`
	Image  string            `toml:"image"`
	Season string            `toml:"season"`
	Names  map[string]string `toml:"names"`
}

type menuFile struct {
	Items []menuItem `toml:"item"`
}

// num は検査を通ったあとの番号を返す。
func (i menuItem) num() int {
	if i.Number == nil {
		return 0
	}
	return *i.Number
}

// label は、エラー文で品を指す書き方。
func (i menuItem) label(index int) string {
	switch {
	case i.Code != "" && i.Number != nil:
		return fmt.Sprintf("品 %q（%d番）", i.Code, *i.Number)
	case i.Code != "":
		return fmt.Sprintf("品 %q", i.Code)
	default:
		return fmt.Sprintf("%d 番目の [[item]]", index+1)
	}
}

// loadMenu は r の menu.toml を読む。書き方の誤り・知らない項目・型の違いは、行番号つきで返す。
func loadMenu(r *repo) (*menuFile, error) {
	raw, err := r.readFile(menuFileName)
	if err != nil {
		return nil, fmt.Errorf("%s の %w", r.dir, err)
	}
	var menu menuFile
	meta, err := toml.Decode(string(raw), &menu)
	if err != nil {
		var parseErr toml.ParseError
		if errors.As(err, &parseErr) {
			return nil, fmt.Errorf("%s の書き方が正しくありません: %s", menuFileName, parseErr.ErrorWithPosition())
		}
		return nil, fmt.Errorf("%s の書き方が正しくありません: %w", menuFileName, err)
	}
	if undecoded := meta.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, key := range undecoded {
			keys = append(keys, key.String())
		}
		return nil, fmt.Errorf("%s に、知らない項目があります（書き間違いの可能性）: %s", menuFileName, strings.Join(keys, ", "))
	}
	return &menu, nil
}

// checkResult は menu.toml 1つの検査結果。
type checkResult struct {
	Errors   []string
	Warnings []string
}

func (r *checkResult) errorf(format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf(format, args...))
}

func (r *checkResult) warnf(format string, args ...any) {
	r.Warnings = append(r.Warnings, fmt.Sprintf(format, args...))
}

// checkMenu は 3.2 の表のうち、menu.toml と images/ だけで決まるものを検査する。
// 前の版との比較は compareWithPrevious、公開中の一覧との照合は verifyPublic が行う。
func checkMenu(r *repo, menu *menuFile) checkResult {
	var result checkResult
	if len(menu.Items) == 0 {
		result.Errors = append(result.Errors, errMenuFileEmpty.Error()+"。[[item]] を足してください")
		return result
	}
	checkNumbers(menu, &result)
	checkCodes(menu, &result)
	checkNames(menu, &result)
	checkSeasonAndFlags(menu, &result)
	checkImages(r, menu, &result)
	checkDatasetMixing(menu, &result)
	return result
}

func checkNumbers(menu *menuFile, result *checkResult) {
	seen := map[int]string{}
	var numbers []int
	for index, item := range menu.Items {
		label := item.label(index)
		if item.Number == nil {
			result.errorf("%s: number がありません。続き番号を書いてください", label)
			continue
		}
		n := *item.Number
		if n < 1 {
			result.errorf("%s: number は1以上にしてください", label)
			continue
		}
		if other, dup := seen[n]; dup {
			result.errorf("%s: 番号 %d が、品 %q と重複しています。番号は品ごとに固定で、別の品には使えません。新しい品は、最後の番号の次にしてください", label, n, other)
			continue
		}
		seen[n] = item.Code
		numbers = append(numbers, n)
	}
	sort.Ints(numbers)
	for i, n := range numbers {
		if n == i+1 {
			continue
		}
		if i == 0 {
			result.errorf("番号が 1 から始まっていません（最小の番号が %d です）。番号は1から抜けなく続けます。止めた品も行を消さず、on_sale = false にしてください", n)
		} else {
			result.errorf("番号が続いていません（%d の次が %d です）。番号は1から抜けなく続けます。止めた品も行を消さず、on_sale = false にしてください", numbers[i-1], n)
		}
		break
	}
}

func checkCodes(menu *menuFile, result *checkResult) {
	seen := map[string]int{}
	for index, item := range menu.Items {
		label := item.label(index)
		switch {
		case item.Code == "":
			result.errorf("%s: code がありません", label)
			continue
		case !codePattern.MatchString(item.Code):
			result.errorf("%s: code は半角の小文字・数字・ハイフンだけにしてください。いったん出した code は変えられないので、出す前に決めてください", label)
		}
		if first, dup := seen[item.Code]; dup {
			result.errorf("%s: code が %d 番目の品と重複しています。code は品ごとに別にしてください", label, first+1)
			continue
		}
		seen[item.Code] = index
	}
}

func checkNames(menu *menuFile, result *checkResult) {
	byLocale := map[string]map[string]string{}
	for _, locale := range nameLocales {
		byLocale[locale] = map[string]string{}
	}
	for index, item := range menu.Items {
		label := item.label(index)
		for locale := range item.Names {
			if !contains(nameLocales, locale) {
				result.errorf("%s: 知らない言語 %q の名前があります。使えるのは %s です", label, locale, strings.Join(nameLocales, " / "))
			}
		}
		for _, locale := range nameLocales {
			name, ok := item.Names[locale]
			switch {
			case !ok || name == "":
				result.errorf("%s: names.%s がありません（空）。4言語すべての名前を書いてください", label, locale)
				continue
			case strings.TrimSpace(name) != name:
				result.errorf("%s: names.%s %q の前後に空白や改行があります。取り除いてください", label, locale, name)
				continue
			case strings.IndexFunc(name, unicode.IsControl) >= 0:
				result.errorf("%s: names.%s %q に改行などの制御文字があります。取り除いてください", label, locale, name)
				continue
			}
			if other, dup := byLocale[locale][name]; dup {
				result.errorf("%s: names.%s %q が、品 %q と同じです。終了した品とも区別できるよう、別の名前にしてください", label, locale, name, other)
			} else {
				byLocale[locale][name] = item.Code
			}
		}
		if ja := item.Names["ja"]; ja != "" {
			switch runes := utf8.RuneCountInString(ja); {
			case runes > maxJapaneseNameRunes:
				result.errorf("%s: 日本語名 %q が %d 文字あります。%d 文字以内にしてください", label, ja, runes, maxJapaneseNameRunes)
			case runes > warnJapaneseNameRunes:
				result.warnf("%s: 日本語名 %q は %d 文字です。配信画面では %d 文字を超えると「…」で省略されます", label, ja, runes, warnJapaneseNameRunes)
			}
		}
	}
}

func checkSeasonAndFlags(menu *menuFile, result *checkResult) {
	for index, item := range menu.Items {
		label := item.label(index)
		if item.OnSale == nil {
			result.errorf("%s: on_sale がありません。販売中なら true、止めるなら false を書いてください", label)
		}
		if item.Season != "" && !seasonPattern.MatchString(item.Season) {
			result.errorf("%s: season は半角の小文字・数字・ハイフンだけにしてください（通年の品は season を書きません）", label)
		}
	}
}

func checkDatasetMixing(menu *menuFile, result *checkResult) {
	samples := 0
	for _, item := range menu.Items {
		if strings.HasPrefix(item.Code, sampleCodePrefix) {
			samples++
		}
	}
	if samples == 0 || samples == len(menu.Items) {
		return
	}
	result.errorf("見本の品（code が %q で始まる）と本物の品が混ざっています。見本は見本だけの一覧に分けてください", sampleCodePrefix)
}

// datasetOf は、全品が見本なら "sample"、1つも見本でなければ "real"。
func datasetOf(menu *menuFile) string {
	for _, item := range menu.Items {
		if !strings.HasPrefix(item.Code, sampleCodePrefix) {
			return datasetReal
		}
	}
	return datasetSample
}

func checkImages(r *repo, menu *menuFile, result *checkResult) {
	present, folderProblem := r.imagesFolder()
	folderReported := false
	for index, item := range menu.Items {
		label := item.label(index)
		switch {
		case item.Image == "":
			result.errorf("%s: image がありません。新しい画像は images/名前.svg、取り込む既存の画像は coffee.svg のように書いてください", label)
		case strings.HasPrefix(item.Image, imagesDirName+"/"):
			if folderProblem != "" {
				if !folderReported {
					result.errorf("%s", folderProblem)
					folderReported = true
				}
				continue
			}
			checkNewImage(r, present, label, item.Image, result)
		case !legacyImageName.MatchString(item.Image):
			result.errorf("%s: image %q の書き方が正しくありません。新しい画像は images/名前.svg、取り込む既存の画像は coffee.svg のように、半角の英数字・ . _ - だけの名前にしてください", label, item.Image)
		}
	}
}

func checkNewImage(r *repo, folderPresent bool, label, image string, result *checkResult) {
	if !newImagePath.MatchString(image) {
		result.errorf("%s: image %q の書き方が正しくありません。images/名前.svg の形（半角の英数字・ . _ - だけ、下の階層なし）にしてください", label, image)
		return
	}
	if !folderPresent {
		result.errorf("%s: 画像 %s がありません。ファイルを置くか、image の名前を直してください", label, image)
		return
	}
	info, err := r.lstat(image)
	switch {
	case errors.Is(err, os.ErrNotExist):
		result.errorf("%s: 画像 %s がありません。ファイルを置くか、image の名前を直してください", label, image)
		return
	case err != nil:
		result.errorf("%s: 画像 %s を調べられません（フォルダの外を指していないか確かめてください）", label, image)
		return
	case !info.Mode().IsRegular():
		result.errorf("%s: 画像 %s は通常のファイルではありません（シンボリックリンクやフォルダは使えません）。ファイルそのものを置いてください", label, image)
		return
	}
	body, err := r.readFile(image)
	if err != nil {
		result.errorf("%s: 画像 %s を読めません: %v", label, image, err)
		return
	}
	for _, problem := range validateSVG(body) {
		result.errorf("%s: 画像 %s: %s", label, image, problem)
	}
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

// ---- menu.json の生成 ----

type catalogNames struct {
	Ja     string `json:"ja"`
	En     string `json:"en"`
	Ko     string `json:"ko"`
	ZhHant string `json:"zh-Hant"`
}

type catalogItem struct {
	Number int          `json:"number"`
	Code   string       `json:"code"`
	Names  catalogNames `json:"names"`
	Image  string       `json:"image"`
	OnSale bool         `json:"onSale"`
}

type catalogFile struct {
	SchemaVersion int           `json:"schemaVersion"`
	Dataset       string        `json:"dataset"`
	Items         []catalogItem `json:"items"`
}

// parseImageBaseURL は、画像のフォルダ（S3 の menu/ に当たる）の URL を検査して、末尾の / を除いて返す。
func parseImageBaseURL(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("画像の URL の基準（--image-base-url または環境変数 MENU_IMAGE_BASE_URL）が指定されていません。メニューの画像を置いているフォルダの https の URL を渡してください")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("画像の URL の基準は、https で始まり、ユーザー情報・クエリ・# を含まない URL にしてください")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// buildCatalog は、検査を通った menu.toml から menu.json の本文を作る。
// 同じ入力からは、並び・書式・末尾の改行まで同じバイト列になる（日時などは入れない）。
func buildCatalog(menu *menuFile, imageBaseURL string) ([]byte, error) {
	items := make([]catalogItem, 0, len(menu.Items))
	for _, item := range menu.Items {
		items = append(items, catalogItem{
			Number: item.num(),
			Code:   item.Code,
			Names:  catalogNames{Ja: item.Names["ja"], En: item.Names["en"], Ko: item.Names["ko"], ZhHant: item.Names["zh-Hant"]},
			Image:  imageBaseURL + "/" + item.Image,
			OnSale: item.OnSale != nil && *item.OnSale,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Number < items[j].Number })

	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(catalogFile{SchemaVersion: menucatalog.SchemaVersion, Dataset: datasetOf(menu), Items: items}); err != nil {
		return nil, fmt.Errorf("menu.json を作れません: %w", err)
	}
	body := buf.Bytes()
	// Bot が読める形であることを、読む側の判定そのもので確かめる。ここで落ちるのは道具の不具合。
	if _, err := menucatalog.Parse(body); err != nil {
		return nil, fmt.Errorf("作った menu.json を Bot が受け入れません（道具の不具合です。報告してください）: %w", err)
	}
	return body, nil
}
