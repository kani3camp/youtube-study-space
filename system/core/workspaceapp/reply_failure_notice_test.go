package workspaceapp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/googleapi"

	"app.modules/core/i18n"
	"app.modules/core/repository"
	"app.modules/core/utils"
	"app.modules/core/youtubebot"
)

const (
	privateDisplayName = "PRIVATE_DISPLAY_NAME_986"
	privateWorkName    = "PRIVATE_WORK_NAME_986"
	privateProviderMsg = "PRIVATE_PROVIDER_BODY_986"
)

// scriptedLiveChatBot は PostMessage の結果を err で固定するテスト用のチャット Bot。
type scriptedLiveChatBot struct {
	err     error
	skipped bool
}

func (b *scriptedLiveChatBot) PostMessageOnce(ctx context.Context, _ string, message string) error {
	return b.PostMessage(ctx, message)
}

func (b *scriptedLiveChatBot) ListMessages(context.Context, repository.LiveChatPosition) (youtubebot.LiveChatPage, error) {
	return youtubebot.LiveChatPage{}, nil
}

func (b *scriptedLiveChatBot) PostMessage(ctx context.Context, _ string) error {
	if b.skipped {
		// 配信の終了で投稿しなかったときの YoutubeLiveChatBot と同じく、投稿せずに nil を返して見送りを記録する。
		youtubebot.RecordPostSkipped(ctx)
	}
	return b.err
}
func (b *scriptedLiveChatBot) BanUser(context.Context, string) error { return nil }

// replyFailureTestApp は、返信の失敗の通知を調べるアプリ。時刻は clock の値を使う。
func replyFailureTestApp(t *testing.T, postErr error) (*WorkspaceApp, *privateOwnerBotFake, *scriptedLiveChatBot, *time.Time) {
	t.Helper()
	owner := &privateOwnerBotFake{}
	chatBot := &scriptedLiveChatBot{err: postErr}
	clock := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	app := &WorkspaceApp{LiveChatBot: chatBot, alertOwnerBot: owner}
	app.replyFailures.now = func() time.Time { return clock }
	return app, owner, chatBot, &clock
}

func quotaError() error {
	return fmt.Errorf("insert live chat message: %w", &googleapi.Error{
		Code:    http.StatusForbidden,
		Message: privateProviderMsg + " " + privateDisplayName,
		Body:    privateProviderMsg,
		Errors:  []googleapi.ErrorItem{{Reason: "quotaExceeded", Message: privateProviderMsg}},
	})
}

func TestMessageToLiveChatFailureNoticeHasNoReplyTextOrProviderBody(t *testing.T) {
	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	app, owner, _, _ := replyFailureTestApp(t, quotaError())
	reply := privateDisplayName + "さん、" + privateWorkName + "で入室しました"
	ctx := withReplyKind(context.Background(), replyKindOfCommand(utils.In))

	app.MessageToLiveChat(ctx, reply)

	require.Len(t, owner.messages, 1)
	notice := owner.messages[0]
	for _, private := range []string{privateDisplayName, privateWorkName, privateProviderMsg, "さん、"} {
		assert.NotContains(t, notice, private)
		assert.NotContains(t, logs.String(), private)
	}
	assert.Contains(t, notice, "!in")
	assert.Contains(t, notice, fmt.Sprintf("%d文字", len([]rune(reply))))
	assert.Contains(t, notice, "kind=http status=403 code=quotaExceeded")
}

// 1回の実行ごとに作り直す Lambda では失敗の数を持ち越せないため、失敗の1回ごとに ERROR ログだけで知らせる。
func TestMessageToLiveChatLogsReplyFailureAsErrorWithoutOwnerMessage(t *testing.T) {
	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	app, owner, chatBot, _ := replyFailureTestApp(t, quotaError())
	app.LogReplyFailures()
	ctx := withReplyKind(context.Background(), "自動退室")
	app.MessageToLiveChat(ctx, privateDisplayName+"さん、"+privateWorkName)
	chatBot.err = nil
	app.MessageToLiveChat(ctx, "reply")

	assert.Empty(t, owner.messages)
	assert.Equal(t, 1, strings.Count(logs.String(), `"level":"ERROR"`))
	for _, want := range []string{"live chat reply failed", `"reply_kind":"自動退室"`, "quotaExceeded"} {
		assert.Contains(t, logs.String(), want)
	}
	for _, private := range []string{privateDisplayName, privateWorkName, privateProviderMsg} {
		assert.NotContains(t, logs.String(), private)
	}
}

func TestMessageToLiveChatFailureNoticeIsFirstSummaryRecovery(t *testing.T) {
	app, owner, chatBot, clock := replyFailureTestApp(t, errors.New(privateProviderMsg))

	// 初報
	app.MessageToLiveChat(context.Background(), "reply 1")
	require.Len(t, owner.messages, 1)
	assert.Contains(t, owner.messages[0], "返信を送れませんでした")
	assert.Contains(t, owner.messages[0], replyKindUnspecified)

	// 失敗が続いても、間隔の前は送らない
	for range 5 {
		*clock = clock.Add(5 * time.Minute)
		app.MessageToLiveChat(context.Background(), "reply")
	}
	require.Len(t, owner.messages, 1)

	// 間隔を過ぎた次の失敗で、まとめを1回送る
	*clock = clock.Add(10 * time.Minute)
	app.MessageToLiveChat(context.Background(), "reply")
	require.Len(t, owner.messages, 2)
	assert.Contains(t, owner.messages[1], "続いています")
	assert.Contains(t, owner.messages[1], "連続7件")
	assert.Contains(t, owner.messages[1], "35分")
	assert.NotContains(t, owner.messages[1], privateProviderMsg)

	// 復旧は1回だけ。以降の成功では送らない
	chatBot.err = nil
	*clock = clock.Add(time.Minute)
	app.MessageToLiveChat(context.Background(), "reply")
	require.Len(t, owner.messages, 3)
	assert.Contains(t, owner.messages[2], "復旧しました")
	assert.Contains(t, owner.messages[2], "36分")
	assert.Contains(t, owner.messages[2], "計7件")
	app.MessageToLiveChat(context.Background(), "reply")
	assert.Len(t, owner.messages, 3)

	// 復旧後の失敗は、また初報から数える
	chatBot.err = errors.New("again")
	app.MessageToLiveChat(context.Background(), "reply")
	require.Len(t, owner.messages, 4)
	assert.Contains(t, owner.messages[3], "返信を送れませんでした")
}

func TestMessageToLiveChatSkippedPostIsNotRecovery(t *testing.T) {
	app, owner, chatBot, clock := replyFailureTestApp(t, errors.New(privateProviderMsg))
	app.MessageToLiveChat(context.Background(), "reply")
	require.Len(t, owner.messages, 1)

	// 配信が終わっていて投稿しなかった（nil）。復旧と数えず、失敗の件数も消さない。
	chatBot.err = nil
	chatBot.skipped = true
	*clock = clock.Add(time.Minute)
	app.MessageToLiveChat(context.Background(), "reply")
	assert.Len(t, owner.messages, 1)

	// 実際に投稿できたときだけ復旧とする。
	chatBot.skipped = false
	*clock = clock.Add(time.Minute)
	app.MessageToLiveChat(context.Background(), "reply")
	require.Len(t, owner.messages, 2)
	assert.Contains(t, owner.messages[1], "復旧しました")
	assert.Contains(t, owner.messages[1], "計1件")
}

func TestMessageToLiveChatSummaryListsDistinctErrorKinds(t *testing.T) {
	app, owner, chatBot, clock := replyFailureTestApp(t, errors.New(privateProviderMsg))
	app.MessageToLiveChat(context.Background(), "reply")
	chatBot.err = quotaError()
	*clock = clock.Add(10 * time.Minute)
	app.MessageToLiveChat(context.Background(), "reply")
	chatBot.err = context.DeadlineExceeded
	*clock = clock.Add(25 * time.Minute)
	app.MessageToLiveChat(context.Background(), "reply")

	require.Len(t, owner.messages, 2)
	summary := owner.messages[1]
	assert.Contains(t, summary, "この間に出たエラーの種類:")
	assert.Contains(t, summary, "kind=http status=403 code=quotaExceeded")
	assert.Contains(t, summary, "kind=timeout")
	assert.NotContains(t, summary, privateProviderMsg)
}

func TestMessageToLiveChatSuccessWithoutFailureSendsNothing(t *testing.T) {
	app, owner, _, _ := replyFailureTestApp(t, nil)

	app.MessageToLiveChat(context.Background(), "reply")

	assert.Empty(t, owner.messages)
}

func TestReplyKindIsFixedLabelNotChatContent(t *testing.T) {
	assert.Equal(t, replyKindUnspecified, replyKindFromContext(context.Background()))
	assert.Equal(t, "座席数の調整", replyKindFromContext(withReplyKind(context.Background(), "座席数の調整")))
	for commandType := utils.In; commandType <= utils.MyPage; commandType++ {
		kind := replyKindOfCommand(commandType)
		assert.True(t, strings.HasPrefix(kind, "!"), "コマンド %d の種類が固定の名前でない: %q", commandType, kind)
	}
}

// failingModeratorBot は送信が必ず失敗するモデレーター向けの Bot。
type failingModeratorBot struct{}

func (failingModeratorBot) SendMessage(context.Context, string) error {
	return errors.New("discord down")
}

func (failingModeratorBot) SendMessageWithError(context.Context, string, error) error {
	return errors.New("discord down")
}

func TestReportModeratorFailureNoticeDoesNotRepeatReportText(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	const reportText = "PRIVATE_REPORT_TEXT_986"
	owner := &spyMessageBot{}
	app := &WorkspaceApp{
		LiveChatBot:        &scriptedLiveChatBot{},
		alertOwnerBot:      owner,
		alertModeratorsBot: failingModeratorBot{},
	}
	app.SetProcessedUser("user-id", privateDisplayName, "", false, false, false)

	require.NoError(t, app.Report(context.Background(), &utils.ReportOption{Message: reportText}))

	// オーナー向けの通報の通知は1回、失敗の通知は文字数とエラーの種類だけで送る。通報の文・表示名・Discord の応答本文は重ねない。
	require.Len(t, owner.messages, 2)
	assert.Contains(t, owner.messages[0], reportText)
	assert.Empty(t, owner.messagesWithError)
	failure := owner.messages[1]
	assert.Contains(t, failure, "通報をモデレーターへ送れませんでした")
	assert.Contains(t, failure, "kind=unknown")
	for _, private := range []string{reportText, privateDisplayName, privateProviderMsg} {
		assert.NotContains(t, failure, private)
	}
}

// 入力の誤りの案内を返せなかったときの通知には、「コマンド以外の発言」ではなく、実態に合う返信の種類を書く。
func TestProcessMessage_ReplyFailureNoticeNamesTheKindOfInputErrorReply(t *testing.T) {
	tests := []struct {
		name     string
		message  string
		wantKind string
	}{
		{name: "コマンドの書き方の誤り", message: "!in min=abc", wantKind: "コマンドの書き方の案内"},
		{name: "検証エラー", message: "!in min=5", wantKind: "!in"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newMissingPrefixHintHarness(t)
			owner := &spyMessageBot{}
			h.app.alertOwnerBot = owner
			h.app.LiveChatBot = &scriptedLiveChatBot{err: errors.New("post failed")}

			h.send(t, "user", tt.message)

			require.Len(t, owner.messages, 1)
			assert.Contains(t, owner.messages[0], "（"+tt.wantKind+"・")
			assert.NotContains(t, owner.messages[0], "コマンド以外")
		})
	}
}
