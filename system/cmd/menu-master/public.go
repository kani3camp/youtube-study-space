package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"app.modules/core/menucatalog"
)

const publicRequestTimeout = 20 * time.Second

// verifyDeadline は、verify-public 全体（一覧と全画像の取得）の制限時間。テストだけが短くする。
var verifyDeadline = 3 * time.Minute

// publicReader は、公開 URL を GET で読むだけの道具。書き込み・認証・リダイレクトの追従はしない。
// エラーには URL を含めない（URL は実行時に外から渡す値で、ログに残さないため）。
type publicReader struct {
	client *http.Client
}

func newPublicReader(client *http.Client) *publicReader {
	if client == nil {
		client = &http.Client{}
	}
	copied := *client
	copied.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &publicReader{client: &copied}
}

type fetched struct {
	Status      int
	ContentType string
	Body        []byte
}

// get は rawURL の本文を最大 limit バイト読む。limit を超えるときは tooLarge を true にして返す。
func (r *publicReader) get(ctx context.Context, rawURL string, limit int64) (fetched, bool, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fetched{}, false, errors.New("https の URL ではありません")
	}
	if u.User != nil {
		return fetched{}, false, errors.New("URL にユーザー情報（user:pass@）があります")
	}
	ctx, cancel := context.WithTimeout(ctx, publicRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fetched{}, false, errors.New("URL を組み立てられません")
	}
	resp, err := r.client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fetched{}, false, errors.New("時間内に応答がありません")
		}
		return fetched{}, false, errors.New("接続できません")
	}
	defer resp.Body.Close() //nolint:errcheck // 読み取り専用の応答を閉じる失敗は結果を変えない。
	out := fetched{Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type")}
	if resp.StatusCode != http.StatusOK {
		return out, false, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fetched{}, false, errors.New("本文を読めません")
	}
	if int64(len(body)) > limit {
		return out, true, nil
	}
	out.Body = body
	return out, false, nil
}

// publicReport は verifyPublic の結果。
type publicReport struct {
	Problems []string
	Notes    []string
}

// publicOptions は verifyPublic の確かめ方。
type publicOptions struct {
	// Images は、一覧が指す画像をすべて取得して確かめる（反映の前の確認）。
	Images bool
	// Exact は、公開中の一覧が generated とバイト単位で同じでなければ落とす（反映の後の確認）。
	Exact bool
	// Initial は、公開中の一覧がまだ無いはずの、最初の反映。一覧がすでにあれば落とす。
	Initial bool
	// Local は、Images のときの、正本の画像（loadLocalImages）。
	Local localImages
}

// localImages は、menu.toml の品と、正本の images/ にある画像の中身。
type localImages struct {
	// Codes は menu.toml にある品の code。
	Codes map[string]bool
	// Managed は、images/ で管理している画像（正本に実物がある）の code ごとの中身。
	// 取り込んだ既存の画像は実物が正本にないので、ここに入らない。
	Managed map[string][]byte
	// Problems は、正本の画像を読めなかったことなど。
	Problems []string
}

func loadLocalImages(r *repo, menu *menuFile) localImages {
	local := localImages{Codes: map[string]bool{}, Managed: map[string][]byte{}}
	for _, item := range menu.Items {
		local.Codes[item.Code] = true
		if !strings.HasPrefix(item.Image, imagesDirName+"/") {
			continue
		}
		body, err := r.readFile(item.Image)
		if err != nil {
			local.Problems = append(local.Problems, fmt.Sprintf("品 %q: 正本の画像を読めません: %v", item.Code, err))
			continue
		}
		local.Managed[item.Code] = body
	}
	return local
}

// verifyPublic は、これから出す一覧（generated = publish/menu.json の本文）を、公開中のものと照らす。読むだけ。
//   - generated が、Bot が受け入れる形であること（通信の前に確かめる）
//   - Initial のとき、generated の番号が code の昇順の位置と同じで、全品が販売中（通信の前に確かめる）
//   - 公開中の一覧の、番号と code の組が、変わっていない・消えていない
//   - Initial でも Exact でもないとき、公開中の一覧にない品が、終了（onSale = false）になっていない
//   - Exact のとき、公開中の一覧が generated とバイト単位で同じ
//   - Images のとき、一覧が指す画像をすべて取得し、種類と中身を確かめる。
//     images/ で管理している画像は、公開側が正本とバイト単位で同じことまで確かめる
//
// 結果に、公開の URL は含めない。
func verifyPublic(ctx context.Context, reader *publicReader, catalogURL string, generated []byte, options publicOptions) publicReport {
	report := verifyPublicRaw(ctx, reader, catalogURL, generated, options)
	known := []string{catalogURL}
	var next catalogFile
	if json.Unmarshal(generated, &next) == nil {
		for _, item := range next.Items {
			known = append(known, item.Image)
		}
	}
	for i, problem := range report.Problems {
		report.Problems[i] = redactKnownURLs(problem, known)
	}
	for i, note := range report.Notes {
		report.Notes[i] = redactKnownURLs(note, known)
	}
	return report
}

// redactKnownURLs は、既知の URL とそのホスト名、および URL らしい文字列を伏せる。
func redactKnownURLs(text string, known []string) string {
	for _, raw := range known {
		if raw == "" {
			continue
		}
		text = strings.ReplaceAll(text, raw, "（URL）")
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			text = strings.ReplaceAll(text, u.Host, "（ホスト）")
		}
	}
	return redactURLs(text)
}

func verifyPublicRaw(ctx context.Context, reader *publicReader, catalogURL string, generated []byte, options publicOptions) publicReport {
	var report publicReport

	// 公開予定の一覧も、Bot と同じ判定で受け入れられることを、通信の前に確かめる。
	nextCatalog, err := menucatalog.Parse(generated)
	if err != nil {
		report.Problems = append(report.Problems, "publish/menu.json が、Bot が受け入れない形になっています。menu-master build で作り直してください: "+err.Error())
		return report
	}
	var nextItems []listedItem
	for _, item := range nextCatalog.Items() {
		nextItems = append(nextItems, listedItem{pair: pair{Number: item.Number, Code: item.Code}, OnSale: item.OnSale})
	}
	if options.Initial {
		// 最初の反映には、比べる相手（公開中の一覧）がない。番号と販売状況は、ここでしか止められない。
		if problems := checkInitial(nextItems); len(problems) > 0 {
			report.Problems = append(report.Problems, problems...)
			return report
		}
	}
	var next catalogFile
	if err := json.Unmarshal(generated, &next); err != nil {
		report.Problems = append(report.Problems, "publish/menu.json を読めません。menu-master build で作り直してください")
		return report
	}

	published, tooLarge, err := reader.get(ctx, catalogURL, menucatalog.MaxBodyBytes)
	switch {
	case err != nil:
		report.Problems = append(report.Problems, "公開中の一覧を取得できません: "+err.Error())
	case options.Initial && (published.Status == http.StatusForbidden || published.Status == http.StatusNotFound):
		report.Notes = append(report.Notes, fmt.Sprintf("公開中の一覧を取得できませんでした（HTTP %d）。最初の反映として扱い、番号と code の組の照合はしていません。閲覧の権限がないときも 403 になるので、一覧が本当に無いかは別に確かめてください", published.Status))
	case options.Initial && published.Status == http.StatusOK:
		report.Problems = append(report.Problems, "公開中の一覧がすでにあります。最初の反映ではないので、--initial を外してください")
	case published.Status != http.StatusOK:
		report.Problems = append(report.Problems, fmt.Sprintf("公開中の一覧を取得できません（HTTP %d）。URL と、一覧が置かれているかを確かめてください。最初の反映なら --initial を指定します", published.Status))
	case tooLarge:
		report.Problems = append(report.Problems, fmt.Sprintf("公開中の一覧が %d バイトを超えています。Bot は読めません", menucatalog.MaxBodyBytes))
	default:
		report.Problems = append(report.Problems, comparePublished(published.Body, nextItems, options.Exact)...)
		switch {
		case bytes.Equal(published.Body, generated):
			report.Notes = append(report.Notes, "公開中の一覧は、publish/menu.json とバイト単位で同じ内容です")
		case options.Exact:
			report.Problems = append(report.Problems, "公開中の一覧が、publish/menu.json と同じ内容ではありません。置き換えができていないか、別の版が置かれています。反映し直すか、少し待ってからもう一度確かめてください")
		default:
			report.Notes = append(report.Notes, "公開中の一覧は、publish/menu.json と内容が違います（反映の前なら正常です）")
		}
	}

	if options.Images {
		report.Problems = append(report.Problems, options.Local.Problems...)
		problems, notes := verifyImages(ctx, reader, next.Items, options.Local)
		report.Problems = append(report.Problems, problems...)
		report.Notes = append(report.Notes, notes...)
	}
	if ctx.Err() != nil {
		report.Problems = append(report.Problems, fmt.Sprintf("全体の制限時間（%s）を超えました。確認が終わっていません。時間をおいてやり直してください", verifyDeadline))
	}
	return report
}

// comparePublished は、公開中の一覧の本文（body）と、これから出す一覧（next）を比べる。
// exact（反映の後の確認）では、公開中の一覧にない終了品は調べない。もう公開した後なので、同じ内容かどうかだけを見る。
func comparePublished(body []byte, next []listedItem, exact bool) []string {
	// 公開中の一覧を読む判定は、Bot と同じ menucatalog をそのまま使う。
	catalog, err := menucatalog.Parse(body)
	if err != nil {
		return []string{"公開中の一覧が、Bot が受け入れない形になっています。反映をやり直す前に、原因を確かめてください: " + err.Error()}
	}
	var released []pair
	for _, item := range catalog.Items() {
		released = append(released, pair{Number: item.Number, Code: item.Code})
	}
	nextPairs := make([]pair, 0, len(next))
	for _, item := range next {
		nextPairs = append(nextPairs, item.pair)
	}
	problems := compareKeys("公開中の一覧", released, nextPairs)
	if !exact {
		problems = append(problems, checkUnpublishedItemsOnSale(released, next)...)
	}
	return problems
}

// imageResult は、画像1つ（URL ごと）の取得と形式の検査の結果。同じ URL の品が複数あっても1回だけ取得する。
type imageResult struct {
	body     []byte
	problems []string // 取得・種類・形式の問題（最初の品にだけ報告する）
	ok       bool     // 本文を取得できたか（正本との照合ができるか）
}

func fetchImage(ctx context.Context, reader *publicReader, imageURL, label, name string) imageResult {
	image, tooLarge, err := reader.get(ctx, imageURL, maxSVGBytes)
	switch {
	case err != nil:
		return imageResult{problems: []string{fmt.Sprintf("%s: 画像 %s を取得できません: %s", label, name, err)}}
	case image.Status != http.StatusOK:
		return imageResult{problems: []string{fmt.Sprintf("%s: 画像 %s を取得できません（HTTP %d）。画像を置いたか、名前が合っているかを確かめてください", label, name, image.Status)}}
	case tooLarge:
		return imageResult{problems: []string{fmt.Sprintf("%s: 画像 %s が %d バイトを超えています", label, name, maxSVGBytes)}}
	}
	result := imageResult{body: image.Body, ok: true}
	if mediaType, _, err := mime.ParseMediaType(image.ContentType); err != nil || mediaType != "image/svg+xml" {
		result.problems = append(result.problems, fmt.Sprintf("%s: 画像 %s の種類（Content-Type）が image/svg+xml ではありません（%s）。置くときの種類を直してください", label, name, quote(image.ContentType)))
	}
	for _, problem := range validateSVG(image.Body) {
		result.problems = append(result.problems, fmt.Sprintf("%s: 画像 %s: %s", label, name, problem))
	}
	return result
}

// verifyImages は、一覧が指す画像を確かめる。取得は URL ごとに1回、正本との照合は品ごとに行う
// （同じ URL を指す品が複数あっても、どの品の照合も飛ばさない）。
func verifyImages(ctx context.Context, reader *publicReader, items []catalogItem, local localImages) (problems, notes []string) {
	fetchedImages := map[string]imageResult{}
	byteChecked, formatOnly := 0, 0
	for _, item := range items {
		if ctx.Err() != nil {
			break
		}
		label := fmt.Sprintf("品 %q（%d番）", item.Code, item.Number)
		name := item.Image[strings.LastIndex(item.Image, "/")+1:]
		if !local.Codes[item.Code] {
			problems = append(problems, fmt.Sprintf("%s: 公開予定の一覧にある品が、menu.toml にありません。menu-master build で作り直してください", label))
			continue
		}

		result, seen := fetchedImages[item.Image]
		if !seen {
			result = fetchImage(ctx, reader, item.Image, label, name)
			fetchedImages[item.Image] = result
			problems = append(problems, result.problems...)
		}
		if !result.ok {
			continue
		}
		if want, managed := local.Managed[item.Code]; managed {
			if bytes.Equal(result.body, want) {
				byteChecked++ // 一致した画像だけを数える
			} else {
				problems = append(problems, fmt.Sprintf("%s: 公開側の画像 %s が、正本の images/ の同じ画像と同じ内容ではありません。別の画像に替わっているか、置き直しが必要です", label, name))
			}
		} else if len(result.problems) == 0 {
			formatOnly++
		}
	}
	notes = append(notes,
		fmt.Sprintf("正本とバイト単位で一致を確かめた画像: %d 枚", byteChecked),
		fmt.Sprintf("形式の検査だけの画像（取り込んだ既存画像。実物が正本にない）: %d 枚", formatOnly))
	return problems, notes
}

// staleProblem は、publish/menu.json（generated）が、今の menu.toml から作られる内容と同じかを確かめる。
// 画像の URL の基準は、publish/menu.json の画像の URL と menu.toml の image から割り出す
// （基準の誤りは、公開中の一覧との照合ではなく、build の入力の問題なので、ここでは問わない）。
// 同じなら空、違えば、先に build が要ることを伝える文を返す。
func staleProblem(menu *menuFile, generated []byte) string {
	const stale = "publish/menu.json が、今の menu.toml から作られる内容と違います。先に menu-master build で作り直してください（build に落ちたまま古い publish/menu.json が残っていないか確かめてください）"
	var published catalogFile
	if err := json.Unmarshal(generated, &published); err != nil || len(menu.Items) == 0 {
		return stale
	}
	imageOf := map[string]string{}
	for _, item := range published.Items {
		imageOf[item.Code] = item.Image
	}
	first := menu.Items[0]
	base, ok := strings.CutSuffix(imageOf[first.Code], "/"+first.Image)
	if !ok {
		return stale
	}
	base, err := parseImageBaseURL(base)
	if err != nil {
		return stale
	}
	expected, err := buildCatalog(menu, base)
	if err != nil || !bytes.Equal(expected, generated) {
		return stale
	}
	return ""
}
