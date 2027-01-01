package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
)

// pair は、一度出したら変えない「番号と code の組」。
type pair struct {
	Number int
	Code   string
}

func pairsOf(menu *menuFile) []pair {
	pairs := make([]pair, 0, len(menu.Items))
	for _, item := range menu.Items {
		pairs = append(pairs, pair{Number: item.num(), Code: item.Code})
	}
	return pairs
}

// compareKeys は、すでに出した組（released）が、これから出す組（next）で変わっていないかを調べる。
// scope は「前の版（正本のブランチ）」「公開中の一覧」のような、released の呼び名。
// 変えた・消した・別の品に使い回した、のどれも、released の組が next に同じ形で残っていないことで見つかる。
func compareKeys(scope string, released, next []pair) []string {
	byCode := make(map[string]int, len(next))
	byNumber := make(map[int]string, len(next))
	for _, p := range next {
		byCode[p.Code] = p.Number
		byNumber[p.Number] = p.Code
	}
	sorted := append([]pair(nil), released...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Number < sorted[j].Number })

	var problems []string
	for _, p := range sorted {
		number, codeKept := byCode[p.Code]
		if codeKept && number == p.Number {
			continue
		}
		who := fmt.Sprintf("品 %q（%d番）", p.Code, p.Number)
		switch {
		case codeKept:
			problems = append(problems, fmt.Sprintf("%s: %sでは %d 番だった品の番号が、%d 番に変わっています。番号は一度出したら変えません。%d 番に戻してください", who, scope, p.Number, number, p.Number))
		default:
			problem := fmt.Sprintf("%s: %sにある品が、消えています。品は消さず、止めるときは on_sale = false にしてください", who, scope)
			if other, reused := byNumber[p.Number]; reused {
				problem = fmt.Sprintf("%s: %sでは %d 番だった品が消え、その番号が別の品 %q に使われています。番号は使い回せません。%q は新しい番号（最後の番号の次）にし、品 %q は元に戻してください", who, scope, p.Number, other, other, p.Code)
			}
			problems = append(problems, problem)
		}
	}
	return problems
}

// checkPrevious は、前の版そのものの検査。品が1つもない版は、指定のまちがいなので落とす
// （空の版と比べると、どの番号も使い回せてしまう）。番号と code の決まりも、前の版にかける。
func checkPrevious(prev *menuFile) []string {
	if len(prev.Items) == 0 {
		return []string{"前の版の menu.toml に品が1つもありません。--prev が正しい版（正本のブランチ）を指しているか確かめてください。最初の取り込みなら、--prev でなく --initial を指定します"}
	}
	var result checkResult
	checkNumbers(prev, &result)
	checkCodes(prev, &result)
	problems := make([]string, 0, len(result.Errors))
	for _, problem := range result.Errors {
		problems = append(problems, "前の版の menu.toml が正しくありません。--prev が正しい版を指しているか確かめてください: "+problem)
	}
	return problems
}

// compareWithPrevious は、前の版（正本のブランチの menu.toml と images/）との比較で落とすものを返す。
//   - 番号と code の組の、変更・削除・使い回し
//   - 前の版にない品の、発売前（on_sale = false）のままの追加
//   - 前の版の images/ の画像の、中身の変更と削除
func compareWithPrevious(prev *repo, prevMenu *menuFile, cur *repo, curMenu *menuFile) []string {
	problems := compareKeys("前の版", pairsOf(prevMenu), pairsOf(curMenu))
	problems = append(problems, checkAddedItemsOnSale(prevMenu, curMenu)...)
	return append(problems, compareImages(prev, cur)...)
}

// checkAddedItemsOnSale は、前の版にない品が on_sale = false なら落とす。
// menu.json は販売していない品の名前と画像も公開するので、発売前の品を足すと、発売より先に見えてしまう。
// 前の版にある品は、すでに公開したものとして、終了しても残せる。
func checkAddedItemsOnSale(prevMenu, curMenu *menuFile) []string {
	released := make(map[string]bool, len(prevMenu.Items))
	for _, item := range prevMenu.Items {
		released[item.Code] = true
	}
	var problems []string
	for index, item := range curMenu.Items {
		if released[item.Code] || item.OnSale == nil || *item.OnSale {
			continue
		}
		problems = append(problems, fmt.Sprintf("%s: 前の版にない新しい品が on_sale = false です。このまま出すと、販売していない品の名前と画像も公開されます。発売するときまで menu.toml に足さないか、いま発売するなら on_sale = true にしてください", item.label(index)))
	}
	return problems
}

// checkUnpublishedItemsOnSale は、公開中の一覧にない品が on_sale = false なら落とす。
// 販売中として正本のブランチに入れたまま公開しなかった品は、前の版にあるので checkAddedItemsOnSale を通る。
// その品を終了に変えて出すと、一度も売っていない品の名前と画像が公開されるので、公開中の一覧と比べて止める。
func checkUnpublishedItemsOnSale(released []pair, next []listedItem) []string {
	published := make(map[string]bool, len(released))
	for _, p := range released {
		published[p.Code] = true
	}
	var problems []string
	for _, item := range next {
		if published[item.Code] || item.OnSale {
			continue
		}
		problems = append(problems, fmt.Sprintf("品 %q（%d番）: 公開中の一覧にない品が on_sale = false です。このまま出すと、公開したことのない品の名前と画像も公開されます。公開を取りやめるなら、この品を menu.toml から消し、公開中の版のコミットを --prev に指定して build し直してください。いま発売するなら on_sale = true にしてください。手順は README の「公開しなかった品を取りやめる」にあります", item.Code, item.Number))
	}
	return problems
}

// listedItem は、番号と code の組に、販売状況を合わせたもの。
type listedItem struct {
	pair
	OnSale bool
}

// listedItemsOf は menu.toml の品を返す。on_sale がない品は checkMenu が落とすので、
// 「販売中ではない」とは重ねて報告しない。
func listedItemsOf(menu *menuFile) []listedItem {
	items := make([]listedItem, 0, len(menu.Items))
	for _, item := range menu.Items {
		items = append(items, listedItem{
			pair:   pair{Number: item.num(), Code: item.Code},
			OnSale: item.OnSale == nil || *item.OnSale,
		})
	}
	return items
}

// checkInitial は、最初の一覧だけの検査。前の版と比べられないので、今の Bot と配信画面の番号に合わせる。
//   - 番号が、code の昇順の位置と同じ。Bot と配信画面は、一覧の取得先が未設定の間、Firestore の menu を
//     code の昇順に並べた位置を番号にする。違う番号で出すと、片方だけが一覧に切り替わっている間に、
//     画面に出た番号で別の品が届く。
//   - 全品が販売中。Firestore の menu には販売状況がなく、載っている品はすべて注文できる。
//
// Firestore の文字列は UTF-8 のバイト順に並ぶ。Go の文字列の比較も同じ順になる。
func checkInitial(items []listedItem) []string {
	sorted := append([]listedItem(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Code < sorted[j].Code })

	var problems []string
	for i, item := range sorted {
		who := fmt.Sprintf("品 %q（%d番）", item.Code, item.Number)
		if want := i + 1; item.Number != want {
			problems = append(problems, fmt.Sprintf("%s: 最初の一覧では %d 番のはずです。今の Bot と配信画面は、code の昇順の位置を番号にしています。menu.toml の number を %d にしてください", who, want, want))
		}
		if !item.OnSale {
			problems = append(problems, fmt.Sprintf("%s: 販売中ではありません。最初の一覧には、今の販売中の品だけを on_sale = true で入れてください", who))
		}
	}
	return problems
}

func compareImages(prev, cur *repo) []string {
	present, problem := prev.imagesFolder()
	if problem != "" {
		return []string{"前の版の " + problem}
	}
	if !present {
		return nil
	}
	if _, curProblem := cur.imagesFolder(); curProblem != "" {
		return nil // 今の版の images/ の問題は、検査で報告する
	}
	entries, err := fs.ReadDir(prev.root.FS(), imagesDirName)
	if err != nil {
		return []string{fmt.Sprintf("前の版の %s/ を読めません: %v", imagesDirName, err)}
	}
	var problems []string
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		rel := imagesDirName + "/" + entry.Name()
		before, err := prev.readFile(rel)
		if err != nil {
			problems = append(problems, fmt.Sprintf("前の版の画像を読めません: %v", err))
			continue
		}
		after, err := cur.readFile(rel)
		switch {
		case errors.Is(err, os.ErrNotExist):
			problems = append(problems, fmt.Sprintf("画像 %s: 前の版にあった画像が消えています。品を前の絵に戻す手順で必要なので、消さずに残してください", rel))
		case err != nil:
			problems = append(problems, fmt.Sprintf("画像 %s を読めません: %v", rel, err))
		case !bytes.Equal(before, after):
			problems = append(problems, fmt.Sprintf("画像 %s: 前の版から中身が変わっています。出した画像は上書きしません。絵を直すときは、別の名前（例: %s）で足し、品の image をそちらに向けてください", rel, suggestedImageName(entry.Name())))
		}
	}
	return problems
}

func suggestedImageName(name string) string {
	base := strings.TrimSuffix(name, ".svg")
	return imagesDirName + "/" + base + "-2.svg"
}
