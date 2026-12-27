package main

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"

	"app.modules/core/menucatalog"
)

// 注文メニューの一覧の読み直しの途中に停止の合図を受けたら、席数の確認も、新しい取得も始めない。
func TestChatLoopStartsNothingWhenStoppedWhileRefreshingMenuCatalog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()
		app := &fakeChatApp{}
		loop := newTestLoop(app)
		loop.maxSeatsInterval = 0
		seatChecks := 0
		loop.checkMaxSeats = func(context.Context) { seatChecks++ }
		loop.refreshMenuCatalog = func(ctx context.Context) {
			time.Sleep(menucatalog.FetchTimeout)
			stop()
			assert.NoError(t, ctx.Err(), "停止の合図では、読み直しと通知を取り消さない")
		}

		loop.run(context.WithoutCancel(stopCtx), stopCtx)

		assert.Zero(t, seatChecks)
		assert.Zero(t, app.lists)
		assert.Equal(t, []int{0}, app.finishedAfter, "待っている入室は済ませる")
		assert.Empty(t, app.owner, "正常な終了として扱う")
	})
}

// 処理していないページを持ったまま、読み直しの途中に停止の合図を受けたら、保存を再試行せずに、取得元の位置を戻して終わる。
func TestChatLoopRestoresPositionWhenStoppedWhileRefreshingMenuCatalog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		chat := &entriesDuringSaveFailure{savedChat: *newSavedChat(slices.Repeat([]saveOutcome{saveLosesReply}, 1000)...)}
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()
		loop := newTestLoop(chat)
		loop.refreshMenuCatalog = func(context.Context) {
			if chat.saves > 0 {
				stop()
			}
		}

		loop.run(context.WithoutCancel(stopCtx), stopCtx)

		assert.Equal(t, []string{"save 1", "save 0", "finish entries"}, chat.steps)
		assert.Empty(t, chat.processed)
		assert.Equal(t, "0", chat.position.PageToken)
	})
}

// 一覧の取得が毎回期限まで返らなくても、取得位置の保存に失敗しても、どの発言もちょうど1回処理する。
func TestChatLoopProcessesEachMessageOnceWhileMenuCatalogHangs(t *testing.T) {
	forEachSaveOutcomes(t, func(t *testing.T, outcomes []saveOutcome) {
		t.Helper()
		chat := newSavedChat(outcomes...)
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()
		defer time.AfterFunc(time.Hour, stop).Stop()
		loop := newTestLoop(chat)
		loop.refreshMenuCatalog = func(context.Context) { time.Sleep(menucatalog.FetchTimeout) }

		loop.run(context.WithoutCancel(stopCtx), stopCtx)

		assert.Equal(t, messagesOfPages(0, pagesInSavedChat), chat.processed)
	})
}
