package workspaceapp

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
)

const unreadCommandTestMessage = "【読み取れない「!」の数】2026-12-20: 1件（まだ一度も座ったことがない人の発言だけ。返事はしていません）"

func ownerMessages(t *testing.T, app *WorkspaceApp) []string {
	t.Helper()
	bot, ok := app.alertOwnerBot.(*spyMessageBot)
	require.True(t, ok)
	return bot.messages
}

func TestProcessMessage_CountsUnreadCommandsWithoutReplying(t *testing.T) {
	for message, counted := range map[string]bool{
		"!in数学": true, "！ｉｎ": true, "!入室": true, "! 入室": true, "!inn 数学": true, "!5分": true,
		"!!": false, "!?": false, "！": false, "/in数学": false, "入室": false,
	} {
		t.Run(message, func(t *testing.T) {
			h := newFirstChatWelcomeHarness(t, 2) // 登録のトランザクションが再試行されても、1件と数える

			h.send(t, firstChatHoldoutUser, message)
			assert.Empty(t, h.takePosts())
			assert.Empty(t, ownerMessages(t, h.app), "その日のうちは知らせない")
			h.app.ReportUnreadCommands(t.Context())
			h.app.ReportUnreadCommands(t.Context())

			if counted {
				assert.Equal(t, []string{unreadCommandTestMessage}, ownerMessages(t, h.app), "件数だけを1回知らせる")
			} else {
				assert.Empty(t, ownerMessages(t, h.app))
			}
		})
	}
}

func TestProcessMessage_DoesNotCountUnreadCommandsOfModerators(t *testing.T) {
	h := newFirstChatWelcomeHarness(t, 1)

	h.sendAs(t, firstChatHoldoutUser, "!in数学", true, false)
	h.sendAs(t, firstChatHoldoutUser, "!in数学", false, true)

	h.app.ReportUnreadCommands(t.Context())
	assert.Empty(t, ownerMessages(t, h.app))
}

func TestCountUnreadCommand_OnlyCountsUsersWhoNeverSat(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	app := &WorkspaceApp{nowFunc: func() time.Time { return now }}

	app.countUnreadCommand("!in数学", repository.UserDoc{LastEntered: now.AddDate(-1, 0, 0)})
	assert.Zero(t, app.unreadCommands.count)

	app.countUnreadCommand("!in数学", repository.UserDoc{RegistrationDate: now.AddDate(-1, 0, 0)})
	assert.Equal(t, 1, app.unreadCommands.count)
}

// 日付（日本時間）が変わった後の最初の発言で、前の日の件数を知らせ、新しい日は0から数える。
func TestProcessMessage_ReportsUnreadCommandsAfterMidnight(t *testing.T) {
	h := newFirstChatWelcomeHarness(t, 1)
	h.now = time.Date(2026, 12, 20, 23, 59, 59, 0, h.now.Location())
	h.send(t, firstChatHoldoutUser, "!in数学")
	require.Empty(t, ownerMessages(t, h.app))

	h.now = h.now.Add(time.Second)
	h.send(t, firstChatHoldoutUser, "!入室")
	assert.Equal(t, []string{unreadCommandTestMessage}, ownerMessages(t, h.app))
	assert.Equal(t, 1, h.app.unreadCommands.count)
}
