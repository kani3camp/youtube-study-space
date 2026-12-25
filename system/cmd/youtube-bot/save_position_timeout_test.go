package main

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"

	"app.modules/core/repository"
)

// firestoreDefaultCommitTimeout は、期限のない ctx で保存したときに、Firestore のライブラリが付ける期限。
const firestoreDefaultCommitTimeout = 60 * time.Second

type lateWrite struct {
	at       time.Time
	position repository.LiveChatPosition
}

// hangingSaveChat は、recoverAt まで保存の応答が返らない chatApp。
type hangingSaveChat struct {
	*savedChat
	recoverAt time.Time
	// written が true なら、応答が返らなかった保存も、保存を始めてから writeDelay の後に書き込まれる。
	written    bool
	writeDelay time.Duration
	pending    []lateWrite
}

func newHangingSaveChat(outage time.Duration) *hangingSaveChat {
	return &hangingSaveChat{savedChat: newSavedChat(), recoverAt: time.Now().Add(outage)}
}

// applyLateWrites は、書き込まれる時刻を過ぎた保存を反映する。
func (c *hangingSaveChat) applyLateWrites() {
	var rest []lateWrite
	for _, write := range c.pending {
		if time.Now().Before(write.at) {
			rest = append(rest, write)
			continue
		}
		c.position = write.position
	}
	c.pending = rest
}

func (c *hangingSaveChat) GetLiveChatPosition(ctx context.Context) (repository.LiveChatPosition, error) {
	c.applyLateWrites()
	return c.savedChat.GetLiveChatPosition(ctx)
}

func (c *hangingSaveChat) SaveLiveChatPosition(ctx context.Context, position repository.LiveChatPosition) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, firestoreDefaultCommitTimeout)
		defer cancel()
	}
	if wait := time.Until(c.recoverAt); wait > 0 {
		started := time.Now()
		select {
		case <-ctx.Done():
			if c.written {
				c.pending = append(c.pending, lateWrite{at: started.Add(c.writeDelay), position: position})
			}
			return ctx.Err() //nolint:wrapcheck // テスト用の偽物
		case <-time.After(wait):
		}
	}
	c.applyLateWrites()
	return c.savedChat.SaveLiveChatPosition(ctx, position)
}

func runUntil(t *testing.T, app chatApp, stopAfter time.Duration) {
	t.Helper()
	stopCtx, stop := context.WithCancel(t.Context())
	defer stop()
	defer time.AfterFunc(stopAfter, stop).Stop()
	newTestLoop(app).run(context.WithoutCancel(stopCtx), stopCtx)
}

// 保存の応答が返らない間は、期限切れを失敗として数えて初報と復旧を1回ずつ知らせる。
// 応答のない保存が書き込まれていてもいなくても、後の保存より遅れて書き込まれても、どの発言もちょうど1回処理する。
func TestChatLoopProcessesEachMessageOnceWhenSavingPositionHangs(t *testing.T) {
	type hang struct {
		written bool
		delay   time.Duration
	}
	cases := map[string]hang{"書き込まれない": {}}
	for delay := time.Duration(0); delay <= 3*time.Minute; delay += 5 * time.Second {
		cases[fmt.Sprintf("%s後に書き込まれる", delay)] = hang{written: true, delay: delay}
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				chat := newHangingSaveChat(90 * time.Second)
				chat.written, chat.writeDelay = tt.written, tt.delay

				runUntil(t, chat, time.Hour)

				assert.Equal(t, messagesOfPages(0, pagesInSavedChat), chat.processed)
				if assert.Len(t, chat.ownerWithErr, 1) {
					assert.Contains(t, chat.ownerWithErr[0], "チャットの取得位置の保存に2回続けて失敗しました")
				}
				if assert.Len(t, chat.owner, 1) {
					assert.Contains(t, chat.owner[0], "チャットの取得位置の保存が復旧しました")
				}
			})
		})
	}
}

// 保存の応答が返らない間に停止を頼まれても、強制終了の期限より十分早く、取得元の位置を戻して終わる。
// 応答のなかった保存が書き込まれていても、次の起動で、どの発言もちょうど1回処理する。
func TestChatLoopRestoresPositionInTimeWhenStoppedWhileSavingHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		chat := newHangingSaveChat(savePositionTimeout + time.Second)
		chat.written = true
		start := time.Now()

		runUntil(t, chat, time.Millisecond)

		assert.LessOrEqual(t, time.Since(start), drainTimeout/2)
		assert.Empty(t, chat.processed)
		assert.Equal(t, "0", chat.position.PageToken)

		runUntil(t, chat, time.Hour)

		assert.Equal(t, messagesOfPages(0, pagesInSavedChat), chat.processed)
	})
}
