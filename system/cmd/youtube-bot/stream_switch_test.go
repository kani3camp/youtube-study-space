package main

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"

	"app.modules/core/repository"
	"app.modules/core/youtubebot"
)

// switchedChat は、"old" の配信が終わり、"new" の配信に切り替わった状態の chatApp。
// 切り替えの保存（取得位置の破棄を含む）は、実物と同じく取得の途中で済ませる。
type switchedChat struct {
	savedChat
	listed []repository.LiveChatPosition
}

func (c *switchedChat) ListLiveChatMessages(ctx context.Context, position repository.LiveChatPosition) (youtubebot.LiveChatPage, error) {
	c.listed = append(c.listed, position)
	if position.LiveChatID == "old" {
		c.position = repository.LiveChatPosition{LiveChatID: "new"}
		position = c.position
	}
	if position.PageToken == "" {
		return youtubebot.LiveChatPage{Next: repository.LiveChatPosition{LiveChatID: "new", PageToken: "1"}, SkippedMessages: 2}, nil
	}
	return c.savedChat.ListLiveChatMessages(ctx, position)
}

// 切り替わった直後のページの保存に失敗しても、前の配信の取得位置には戻らない。ページを持って保存だけを再試行し、
// 飛ばした発言は、保存できたときに1回だけ知らせる。
func TestChatLoopKeepsSwitchedPageAndRetriesOnlyTheSave(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		chat := &switchedChat{savedChat: savedChat{
			position: repository.LiveChatPosition{LiveChatID: "old", PageToken: "9"},
			outcomes: []saveOutcome{saveFails},
		}}
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()
		time.AfterFunc(time.Hour, stop)

		newTestLoop(chat).run(context.WithoutCancel(stopCtx), stopCtx)

		assert.Equal(t, []repository.LiveChatPosition{
			{LiveChatID: "old", PageToken: "9"},
			{LiveChatID: "new", PageToken: "1"},
		}, chat.listed[:2], "保存できなかったページは取り直さず、保存だけを再試行する")
		assert.Equal(t, messagesOfPages(1, pagesInSavedChat), chat.processed)
		if assert.Len(t, chat.owner, 1) {
			assert.Contains(t, chat.owner[0], "それまでの発言2件は")
		}
	})
}

// endingChat は、保存に1回失敗したあと、配信が終わる（"chat" から "new" に切り替わる）chatApp。
type endingChat struct {
	savedChat
	ended  bool
	listed []repository.LiveChatPosition
}

func (c *endingChat) SaveLiveChatPosition(ctx context.Context, position repository.LiveChatPosition) error {
	err := c.savedChat.SaveLiveChatPosition(ctx, position)
	if err != nil {
		c.ended = true // 保存を再試行している間に、配信が終わる
	}
	return err
}

func (c *endingChat) ListLiveChatMessages(ctx context.Context, position repository.LiveChatPosition) (youtubebot.LiveChatPage, error) {
	c.listed = append(c.listed, position)
	if position.LiveChatID == "chat" && c.ended {
		// 終わった配信からは取り直せない。実物と同じく、新しい配信への切り替えを保存して、そのチャットを取得位置なしで取得する。
		c.position = repository.LiveChatPosition{LiveChatID: "new"}
		return youtubebot.LiveChatPage{Next: repository.LiveChatPosition{LiveChatID: "new", PageToken: "1"}, SkippedMessages: 2}, nil
	}
	if position.LiveChatID == "new" && position.PageToken == "" {
		return youtubebot.LiveChatPage{Next: repository.LiveChatPosition{LiveChatID: "new", PageToken: "1"}, SkippedMessages: 2}, nil
	}
	page, err := c.savedChat.ListLiveChatMessages(ctx, repository.LiveChatPosition{LiveChatID: "chat", PageToken: position.PageToken})
	page.Next.LiveChatID = position.LiveChatID
	return page, err
}

// 取得したページを保存できない間に配信が終わっても、取得済みの発言は失われず、1回だけ処理される。
// 終わった配信からは取り直せないので、ページを持って保存だけを再試行する。
func TestChatLoopDoesNotLoseFetchedPageWhenStreamEndsWhileSaveFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		chat := &endingChat{savedChat: *newSavedChat(saveFails)}
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()
		time.AfterFunc(time.Hour, stop)

		newTestLoop(chat).run(context.WithoutCancel(stopCtx), stopCtx)

		assert.Equal(t, messagesOfPages(0, pagesInSavedChat), chat.processed, "終わった配信の最後のページも、1回だけ処理する")
		count := 0
		for _, position := range chat.listed {
			if position.LiveChatID == "chat" && position.PageToken == "0" {
				count++
			}
		}
		assert.Equal(t, 1, count, "保存できなかったページを取り直さない")
	})
}
