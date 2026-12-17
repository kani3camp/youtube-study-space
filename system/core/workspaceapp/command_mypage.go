package workspaceapp

import (
	"context"
	"log/slog"
	"unicode/utf8"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/utils"
	"app.modules/core/youtubebot"
)

// ConfigureMyPageEntryURL は環境変数 MYPAGE_PUBLIC_ENTRY_URL の値でマイページのコマンドを有効にする。
// 起動時に1回だけ呼ぶ。空の値は未設定として何も記録しない。不正な値のときはコマンドを無効のままにして、
// 値は出さずに理由だけを警告する。
func (app *WorkspaceApp) ConfigureMyPageEntryURL(ctx context.Context, raw string) {
	entryURL, err := utils.BuildMyPageEntryURL(raw)
	if err != nil {
		app.myPageEntryURL = ""
		slog.WarnContext(ctx, "the my page command is disabled because "+utils.MyPageEntryURLEnv+" is invalid",
			"reason", err.Error())
		return
	}
	app.myPageEntryURL = entryURL
	if entryURL != "" {
		slog.InfoContext(ctx, "the my page command is enabled")
	}
}

// ReplyMyPageEntry はマイページの入口の URL を返信する。
// 入室の有無にかかわらず誰でも使え、この処理では座席・利用者・作業時間のデータを読み書きしない。
// 初めて発言した人の登録は、ほかの発言と同じく、コマンドの処理より前に ProcessMessage が行う。
// 返信の頻度は !info や !rank と同じく制限しない。
func (app *WorkspaceApp) ReplyMyPageEntry(ctx context.Context) {
	if app.myPageEntryURL == "" {
		return
	}
	message := i18nmsg.CommandMyPageEntry(app.ProcessedUserDisplayName, app.myPageEntryURL)
	// 長い表示名で上限を超えると、メッセージが分割されて URL が途中で切れる。表示名を省いて URL を保つ。
	if utf8.RuneCountInString(message) > youtubebot.MaxLiveChatMessageLength {
		message = i18nmsg.CommandMyPageEntryAnonymous(app.myPageEntryURL)
	}
	app.MessageToLiveChat(ctx, message)
}
