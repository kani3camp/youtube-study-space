package workspaceapp

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
)

const unreadCommandTestMessage = "【読み取れない「!」の数】2026-12-20: 1件（まだ一度も座ったことがない人の発言だけ。返事はしていません）"

func ownerMessages(t *testing.T, app *WorkspaceApp) []string {
	t.Helper()
	app.unreadCommands.reports.Wait()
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
	app := &WorkspaceApp{}

	app.countUnreadCommand("!in数学", repository.UserDoc{LastEntered: now.AddDate(-1, 0, 0)}, now)
	assert.Zero(t, app.unreadCommands.count)

	app.countUnreadCommand("!in数学", repository.UserDoc{RegistrationDate: now.AddDate(-1, 0, 0)}, now)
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

// 発言の処理の途中で0時をまたいでも、受け取った日の1件と数え、前の日の件数を失わない。
func TestProcessMessage_CountsUnreadCommandOnReceivedDay(t *testing.T) {
	h := newFirstChatWelcomeHarness(t, 1)
	midnight := time.Date(2026, 12, 21, 0, 0, 0, 0, h.now.Location())
	h.now = midnight.Add(-time.Minute)
	h.send(t, firstChatHoldoutUser, "!in数学")

	calls := 0
	h.app.nowFunc = func() time.Time {
		if calls++; calls == 1 {
			return midnight.Add(-time.Second)
		}
		return midnight.Add(time.Second)
	}
	h.send(t, firstChatHoldoutUser, "!in英語")
	require.Greater(t, calls, 1, "処理の途中で0時をまたいでいる")
	require.Empty(t, ownerMessages(t, h.app))

	h.send(t, firstChatHoldoutUser, "!入室")
	assert.Equal(t, []string{"【読み取れない「!」の数】2026-12-20: 2件（まだ一度も座ったことがない人の発言だけ。返事はしていません）"}, ownerMessages(t, h.app))
	assert.Equal(t, 1, h.app.unreadCommands.count)
}

// hangingOwnerBot は、応答しない Discord。ignoreDeadline なら、期限が来ても release まで戻らない。
type hangingOwnerBot struct {
	spyMessageBot
	ignoreDeadline bool
	release        chan struct{}
}

func (b *hangingOwnerBot) SendMessage(ctx context.Context, _ string) error {
	if b.ignoreDeadline {
		<-b.release
		return nil
	}
	<-ctx.Done()
	return errors.New("synthetic timeout")
}

// Discord が応答しなくても、発言の処理は待たず、停止は決めた期限までしか待たない。
func TestUnreadCommandReportDoesNotBlockChatOrStop(t *testing.T) {
	for name, ignoreDeadline := range map[string]bool{"期限で戻る": false, "期限が来ても戻らない": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newFirstChatWelcomeHarness(t, 1)
				bot := &hangingOwnerBot{ignoreDeadline: ignoreDeadline, release: make(chan struct{})}
				h.app.alertOwnerBot = bot
				h.send(t, firstChatHoldoutUser, "!in数学")
				start := time.Now()

				h.now = h.now.AddDate(0, 0, 1)
				h.send(t, firstChatHoldoutUser, "!in数学")
				h.app.ReportUnreadCommands(t.Context())
				assert.Zero(t, time.Since(start), "発言の処理は送信を待たない")

				h.app.WaitUnreadCommandReports()
				assert.Equal(t, unreadCommandReportTimeout, time.Since(start))
				close(bot.release)
			})
		})
	}
}
