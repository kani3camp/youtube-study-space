// menu-master は、注文メニューの正本（menu.toml と画像）を検査し、公開する menu.json を作る。
//
// 使い方:
//
//	menu-master check         [--dir DIR] (--prev PREV_DIR | --initial) [--image-base-url URL]
//	menu-master build         [--dir DIR] (--prev PREV_DIR | --initial)  --image-base-url URL
//	menu-master verify-public [--dir DIR] [--catalog-url URL] [--images] [--exact | --initial]
//
// DIR は menu.toml・images/・publish/ を持つフォルダ（既定は今のフォルダ）。
// PREV_DIR は前の版（正本の main）を展開したフォルダ。git の操作はこの道具に入れず、呼ぶ側が用意する。
// 前の版が無いのは最初の取り込みだけで、そのときは --initial を明示する（--prev と同時には使えない）。
//
// 公開の URL は引数か環境変数（MENU_IMAGE_BASE_URL / MENU_CATALOG_URL）で受け取り、コードには書かない。
// この道具は S3 にも Firestore にも書かない。verify-public は公開 URL を GET で読むだけである。
//
// 終了コード: 0=通った / 1=検査に落ちた / 2=使い方か読み書きの失敗。
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

const (
	envImageBaseURL = "MENU_IMAGE_BASE_URL"
	envCatalogURL   = "MENU_CATALOG_URL"

	exitOK       = 0
	exitCheckNG  = 1
	exitUsageErr = 2
)

type app struct {
	stdout, stderr io.Writer
	getenv         func(string) string
	httpClient     *http.Client
}

func main() {
	a := &app{stdout: os.Stdout, stderr: os.Stderr, getenv: os.Getenv}
	os.Exit(a.run(context.Background(), os.Args[1:]))
}

// say は出力先へ書く。端末への書き込みの失敗は、検査の結果を変えないので扱わない。
func (a *app) say(w io.Writer, format string, args ...any) {
	fmt.Fprintf(w, format, args...) //nolint:errcheck // 端末への書き込みの失敗は、検査の結果を変えない。
}

func (a *app) usage() int {
	a.say(a.stderr, "%s", `使い方:
  menu-master check         [--dir DIR] (--prev PREV_DIR | --initial) [--image-base-url URL]
  menu-master build         [--dir DIR] (--prev PREV_DIR | --initial)  --image-base-url URL
  menu-master verify-public [--dir DIR] [--catalog-url URL] [--images] [--exact | --initial]

環境変数 MENU_IMAGE_BASE_URL / MENU_CATALOG_URL でも URL を渡せます（引数が優先）。
`)
	return exitUsageErr
}

func (a *app) run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		return a.usage()
	}
	switch args[0] {
	case "check":
		return a.runCheck(args[1:], false)
	case "build":
		return a.runCheck(args[1:], true)
	case "verify-public":
		return a.runVerifyPublic(ctx, args[1:])
	default:
		a.say(a.stderr, "知らないサブコマンドです: %s\n", args[0])
		return a.usage()
	}
}

func (a *app) newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	return fs
}

func (a *app) fail(format string, args ...any) int {
	a.say(a.stderr, format+"\n", args...)
	return exitUsageErr
}

func (a *app) printLines(w io.Writer, prefix string, lines []string) {
	for _, line := range lines {
		a.say(w, "%s%s\n", prefix, line)
	}
}

// runCheck は check と build の共通の流れ。検査に落ちたら、build でも menu.json を書かない。
func (a *app) runCheck(args []string, write bool) int {
	name := "check"
	if write {
		name = "build"
	}
	fs := a.newFlagSet(name)
	dir := fs.String("dir", ".", "menu.toml・images/・publish/ があるフォルダ")
	prevDir := fs.String("prev", "", "前の版（正本の main）を展開したフォルダ")
	initial := fs.Bool("initial", false, "最初の取り込み（前の版が無い）。--prev と同時には使えない")
	// 既定値に環境変数の URL を入れない（使い方の表示に URL が出るため）。
	imageBase := fs.String("image-base-url", "", "画像のフォルダの https URL（省くと環境変数 "+envImageBaseURL+"）")
	if err := fs.Parse(args); err != nil {
		return exitUsageErr
	}
	if fs.NArg() != 0 {
		return a.usage()
	}
	if (*prevDir == "") == !*initial {
		return a.fail("前の版の指定は、--prev か --initial のどちらか1つだけ必要です。番号と code の組が変わっていないかを前の版と比べるため、省けません。最初の取り込みのときだけ --initial を指定します")
	}
	if *imageBase == "" {
		*imageBase = a.getenv(envImageBaseURL)
	}

	cur, err := openRepo(*dir)
	if err != nil {
		return a.fail("%v", err)
	}
	defer cur.close()
	menu, err := loadMenu(cur)
	if err != nil {
		return a.fail("%v", err)
	}
	result := checkMenu(cur, menu)

	if *initial {
		result.Errors = append(result.Errors, checkInitial(initialItemsOf(menu))...)
	}
	if *prevDir != "" {
		same, err := sameFolder(*dir, *prevDir)
		if err != nil {
			return a.fail("%v", err)
		}
		if same {
			return a.fail("--prev が --dir と同じフォルダです（シンボリックリンク経由を含む）。前の版には、正本の main を別の場所に展開したものを指定してください")
		}
		prev, err := openRepo(*prevDir)
		if err != nil {
			return a.fail("前の版を読めません: %v", err)
		}
		defer prev.close()
		prevMenu, err := loadMenu(prev)
		if err != nil {
			return a.fail("前の版を読めません: %v", err)
		}
		result.Errors = append(result.Errors, checkPrevious(prevMenu)...)
		result.Errors = append(result.Errors, compareWithPrevious(prev, prevMenu, cur, menu)...)
	}

	var generated []byte
	stale := false // menu.toml の検査には通ったが、publish/menu.json が今の menu.toml から作った結果と違う
	publishExists, err := cur.exists(publishRelPath)
	if err != nil {
		return a.fail("%v", err)
	}
	if len(result.Errors) == 0 && (write || publishExists) {
		base, err := parseImageBaseURL(*imageBase)
		if err != nil {
			if write {
				return a.fail("%v", err)
			}
			result.errorf("%s があるので、menu.toml から作り直した結果と比べます。%v", publishRelPath, err)
		} else if generated, err = buildCatalog(menu, base); err != nil {
			return a.fail("%v", err)
		}
	}
	if len(result.Errors) == 0 && !write && generated != nil {
		current, err := cur.readFile(publishRelPath)
		switch {
		case err != nil:
			return a.fail("%v", err)
		case !bytes.Equal(current, generated):
			stale = true
		}
	}

	a.printLines(a.stderr, "警告: ", result.Warnings)
	if len(result.Errors) > 0 {
		notWritten := ""
		if write {
			notWritten = "menu.json は書いていません。"
		}
		a.say(a.stderr, "検査に落ちました（%d 件）。%s\n", len(result.Errors), notWritten)
		a.printLines(a.stderr, "  - ", result.Errors)
		return exitCheckNG
	}

	if stale {
		a.say(a.stderr, "menu.toml の検査には通りました。ただし、%s が、menu.toml から作った結果と違います（build がまだ、または古いままです）。menu-master build で作り直してください。\n", publishRelPath)
		return exitCheckNG
	}

	if write {
		if err := cur.writeFileAtomic(publishRelPath, generated); err != nil {
			return a.fail("%s を書けません: %v", publishRelPath, err)
		}
		a.say(a.stdout, "検査に通りました。%s を書きました（%d品、販売中 %d品）。\n", publishRelPath, len(menu.Items), onSaleCount(menu))
		return exitOK
	}
	a.say(a.stdout, "検査に通りました（%d品、販売中 %d品）。\n", len(menu.Items), onSaleCount(menu))
	return exitOK
}

func onSaleCount(menu *menuFile) int {
	n := 0
	for _, item := range menu.Items {
		if item.OnSale != nil && *item.OnSale {
			n++
		}
	}
	return n
}

func (a *app) runVerifyPublic(ctx context.Context, args []string) int {
	fs := a.newFlagSet("verify-public")
	dir := fs.String("dir", ".", "menu.toml・images/・publish/ があるフォルダ")
	catalogURL := fs.String("catalog-url", "", "公開中の menu.json の https URL（省くと環境変数 "+envCatalogURL+"）")
	images := fs.Bool("images", false, "一覧が指す画像をすべて取得して、種類と中身を確かめる（反映の前の確認）")
	exact := fs.Bool("exact", false, "公開中の一覧が publish/menu.json とバイト単位で同じことを確かめる（反映の後の確認）")
	initial := fs.Bool("initial", false, "最初の反映（公開中の一覧がまだ無いはず）。--exact と同時には使えない")
	if err := fs.Parse(args); err != nil {
		return exitUsageErr
	}
	if fs.NArg() != 0 {
		return a.usage()
	}
	if *exact && *initial {
		return a.fail("--exact（反映の後の確認）と --initial（最初の反映の前）は同時に使えません")
	}
	if *catalogURL == "" {
		*catalogURL = a.getenv(envCatalogURL)
	}
	if strings.TrimSpace(*catalogURL) == "" {
		return a.fail("公開中の一覧の URL（--catalog-url または環境変数 %s）が指定されていません", envCatalogURL)
	}
	if u, err := url.Parse(*catalogURL); err == nil && u.User != nil {
		return a.fail("公開中の一覧の URL にユーザー情報（user:pass@）は含められません。認証つきの URL は使いません")
	}

	cur, err := openRepo(*dir)
	if err != nil {
		return a.fail("%v", err)
	}
	defer cur.close()
	generated, err := cur.readFile(publishRelPath)
	if err != nil {
		return a.fail("先に menu-master build で作ってください: %v", err)
	}
	options := publicOptions{Images: *images, Exact: *exact, Initial: *initial}
	if *images || *exact {
		menu, err := loadMenu(cur)
		if err != nil {
			return a.fail("%v", err)
		}
		if *exact {
			// build に落ちて古い publish/menu.json が残っていても、「公開できた」と誤解しないように、
			// 公開中の一覧と比べる前に、今の menu.toml から作られる内容と同じかを確かめる。
			if problem := staleProblem(menu, generated); problem != "" {
				a.say(a.stderr, "公開中の内容との照合に落ちました（1 件）。\n  - %s\n", problem)
				return exitCheckNG
			}
		}
		options.Local = loadLocalImages(cur, menu)
	}

	ctx, cancel := context.WithTimeout(ctx, verifyDeadline)
	defer cancel()
	report := verifyPublic(ctx, newPublicReader(a.httpClient), *catalogURL, generated, options)
	if len(report.Problems) > 0 {
		a.say(a.stderr, "公開中の内容との照合に落ちました（%d 件）。\n", len(report.Problems))
		a.printLines(a.stderr, "  - ", report.Problems)
		a.printLines(a.stdout, "", report.Notes)
		return exitCheckNG
	}
	a.printLines(a.stdout, "", report.Notes)
	a.say(a.stdout, "公開中の一覧との照合に通りました。\n")
	if *images {
		a.say(a.stdout, "一覧が指す画像は、すべて取得でき、種類と中身も正しいです。\n")
	}
	return exitOK
}
