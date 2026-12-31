package workspaceapp

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/menucatalog"
	"app.modules/core/repository"
	"app.modules/core/workspaceapp/usecase"
)

// MenuCatalogURLEnv は、注文メニューの一覧（menu.json）の公開 URL を渡す環境変数名。
// 未設定なら、一覧は Firestore の menu から起動時に1回だけ読み、番号は code の昇順の位置で決める。
// 設定されていれば、Firestore の menu は注文の解決に使わず、一覧に明記された番号と販売状況で解決する。
const MenuCatalogURLEnv = "MENU_CATALOG_URL"

// menuCatalogSource は、公開された一覧を読み直しながら保持するもの。本番では *menucatalog.Source。
type menuCatalogSource interface {
	// Current は最後に受け入れた一覧を返す。一度も読めていなければ nil。
	Current() *menucatalog.Catalog
	// RefreshIfDue は、前回から間隔が空いていれば一覧を読み直す。
	RefreshIfDue(ctx context.Context, now time.Time) menucatalog.RefreshResult
}

// ConfigureMenuCatalog は、rawURL が空でなければ、注文の解決を公開された一覧に切り替える。
// rawURL が空なら何も変えない（Firestore の menu を使う）。前後の空白は、配信画面と同じく除いて読む。
// URL が不正でも一覧を「読めていない」状態で動き続け、注文だけを案内して断る。
// URL の値はログにも通知にも出さない。
func (app *WorkspaceApp) ConfigureMenuCatalog(ctx context.Context, rawURL string) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		slog.InfoContext(ctx, "menu catalog is disabled; using the menu documents in Firestore", "env", MenuCatalogURLEnv)
		return
	}
	app.menuCatalog = menucatalog.NewSource(rawURL)
	slog.InfoContext(ctx, "menu catalog is enabled", "env", MenuCatalogURLEnv)
}

// RefreshMenuCatalog は、前回から60秒以上経っていれば一覧を読み直す。取得先が未設定なら何もしない。
// 1回の取得は2秒で打ち切られるため、チャットを読むループの先頭から呼んでよい。
// 失敗しても、最後に読めた一覧で注文を受け付け続ける。
func (app *WorkspaceApp) RefreshMenuCatalog(ctx context.Context) {
	if app.menuCatalog == nil {
		return
	}
	result := app.menuCatalog.RefreshIfDue(ctx, app.currentTime())
	if !result.Attempted {
		return
	}
	if result.Err != nil {
		slog.WarnContext(ctx, "failed to refresh the menu catalog",
			"error", result.Err.Error(), "consecutive_failures", result.ConsecutiveFailures)
		if result.NotifyFailure {
			state := "最後に読めた一覧で続けています。"
			if app.menuCatalog.Current() == nil {
				state = "まだ一度も読み込めていないため、注文を受け付けられていません。"
			}
			app.MessageToOwner(ctx, fmt.Sprintf("メニューの一覧を%d回続けて読み込めていません（%s）。%s",
				result.ConsecutiveFailures, result.Err.Error(), state))
		}
		return
	}
	if result.Updated {
		slog.InfoContext(ctx, "menu catalog updated", "on_sale_count", result.OnSaleCount)
		app.MessageToOwner(ctx, fmt.Sprintf("メニューの一覧を読み込みました（販売中%d品）", result.OnSaleCount))
	}
}

// resolveMenuOrder は注文番号を品に解決する。
//
// 一覧が設定されているときは、番号が一覧に明記された品だけを返す。終了した品、一覧にない番号、
// 一覧を読めていないときは、品の代わりに案内（unavailable）を返す。どの場合も別の品を返さない。
// 一覧がないときは、従来どおり Firestore の menu の位置で解決する。範囲外は error。
func (app *WorkspaceApp) resolveMenuOrder(number int) (item repository.MenuDoc, unavailable *usecase.MenuUnavailable, err error) {
	if app.menuCatalog == nil {
		item, err = app.GetMenuItemByNumber(number)
		return item, nil, err
	}
	catalog := app.menuCatalog.Current()
	if catalog == nil {
		return repository.MenuDoc{}, &usecase.MenuUnavailable{Reason: usecase.MenuCatalogNotLoaded, Number: number}, nil
	}
	found, ok := catalog.Lookup(number)
	switch {
	case !ok:
		return repository.MenuDoc{}, &usecase.MenuUnavailable{Reason: usecase.MenuNotFound, Number: number}, nil
	case !found.OnSale:
		return repository.MenuDoc{}, &usecase.MenuUnavailable{Reason: usecase.MenuEnded, Number: number, MenuName: found.Name}, nil
	}
	return repository.MenuDoc{Code: found.Code, Name: found.Name}, nil, nil
}

// validateMenuNumber は、注文番号の書き方を検査する。誤りがあれば利用者向けの文言を返す。
// 一覧が設定されているときは、品があるかどうかを注文の時点で一覧から引くため、0以下だけを断る。
func (app *WorkspaceApp) validateMenuNumber(number int) string {
	if app.menuCatalog != nil {
		if number < 1 {
			return i18nmsg.ValidateNonOneOrMoreMenuNumber()
		}
		return ""
	}
	if number < 1 || number > len(app.SortedMenuItems) {
		return i18nmsg.ValidateInvalidMenuNumberRange(len(app.SortedMenuItems))
	}
	return ""
}
