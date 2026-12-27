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
// scope は「前の版（main）」「公開中の一覧」のような、released の呼び名。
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
		return []string{"前の版の menu.toml に品が1つもありません。--prev が正しい版（正本の main）を指しているか確かめてください。最初の取り込みなら、--prev でなく --initial を指定します"}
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

// compareWithPrevious は、前の版（main の menu.toml と images/）との比較で落とすものを返す。
//   - 番号と code の組の、変更・削除・使い回し
//   - 前の版の images/ の画像の、中身の変更と削除
func compareWithPrevious(prev *repo, prevMenu *menuFile, cur *repo, curMenu *menuFile) []string {
	problems := compareKeys("前の版", pairsOf(prevMenu), pairsOf(curMenu))
	return append(problems, compareImages(prev, cur)...)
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
