package workspaceapp

import (
	"context"
	"log/slog"

	"app.modules/core/hintjudge"
)

// StartChatHintJudge は、環境変数が count のときだけ、返信はせず件数だけを数える案内の判定を始める。
// 既定（未設定・off）では何もしない。count なのに API キーがない、またはモードの値が不正なときは、
// 判定を無効にして警告を 1 回だけ出し、Bot の起動は続ける。返す stop は Bot の終了時に呼ぶ。
//
// 呼ぶのは、チャットの処理を始める前の 1 回だけ。
func (app *WorkspaceApp) StartChatHintJudge(ctx context.Context, getenv func(string) string) (stop func()) {
	mode, apiKey, issue := hintjudge.ModeFromEnv(getenv)
	switch issue {
	case hintjudge.IssueInvalidMode:
		slog.WarnContext(ctx, "chat hint judge disabled: invalid mode", "error_class", "chat_hint_judge_invalid_mode", "env", hintjudge.EnvMode)
	case hintjudge.IssueMissingAPIKey:
		slog.WarnContext(ctx, "chat hint judge disabled: api key is missing", "error_class", "chat_hint_judge_missing_api_key", "env", hintjudge.EnvAPIKey)
	}
	if mode != hintjudge.ModeCount {
		return func() {}
	}

	app.chatHintJudge = hintjudge.New(hintjudge.Config{
		APIKey:      apiKey,
		BaseURL:     app.chatHintJudgeBaseURL,
		Now:         app.currentTime,
		NotifyOwner: app.MessageToOwner,
	})
	slog.InfoContext(ctx, "chat hint judge started in count-only mode")
	return app.chatHintJudge.Start(ctx)
}

// submitChatHintJudge は、プレフィックスのない発言を案内の判定へ回す。待たずに戻り、返信も座席の変更もしない。
// 判定は別の goroutine で動くため、ProcessedUser* などの共有状態は渡す前にここで値として取り出す。
// matchedRule は、`utils.DetectMissingPrefixHint` のルールが案内の対象と判定した発言か。
// ngWordFlagged は、NG ワードの確認が正常に終わらなかった、または通知だけの NG ワードに一致した発言か。
// どちらの発言も外部へ送らない。
func (app *WorkspaceApp) submitChatHintJudge(commandString string, matchedRule, ngWordFlagged bool) {
	if app.chatHintJudge == nil {
		return
	}
	app.chatHintJudge.Submit(hintjudge.Message{
		Text:               commandString,
		SenderKey:          app.ProcessedUserID,
		IsModeratorOrOwner: app.ProcessedUserIsModeratorOrOwner,
		IsBot:              app.ProcessedUserID == app.Configs.LiveChatBotChannelID,
		GuidedByRule:       matchedRule,
		NGWordUnchecked:    ngWordFlagged,
	})
}
