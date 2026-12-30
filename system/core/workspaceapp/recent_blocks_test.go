package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// banningChatBot は、返信とブロックの回数を数えるテスト用のチャット Bot。
type banningChatBot struct {
	scriptedLiveChatBot

	posts, bans int
	banErr      error
}

func (b *banningChatBot) PostMessage(context.Context, string) error {
	b.posts++
	return nil
}

func (b *banningChatBot) BanUser(context.Context, string) error {
	b.bans++
	return b.banErr
}

// ブロックの対象にした人の、取得済みのページに残っている発言は、ブロックの成否によらず処理しない。
func TestProcessMessage_IgnoresRemainingMessagesOfBlockedUser(t *testing.T) {
	config := NewNGWordConfig([]string{"荒らし"}, nil, nil, nil)
	for name, banErr := range map[string]error{"ブロックできた": nil, "ブロックの失敗": errors.New("ban failed")} {
		t.Run(name, func(t *testing.T) {
			h := newCommandRateHarness(t)
			bot := &banningChatBot{banErr: banErr}
			h.app.LiveChatBot = bot
			h.app.logModeratorsBot = h.moderators
			// handled は、発言を処理して Bot が返信したかを返す。
			// 処理しなかったときは、ブロックを試みて席を調べた発言を除き、Firestore も読まない。
			handled := func(userID, message string, isModerator bool) bool {
				posts, reads, bans := bot.posts, h.reads, bot.bans
				require.NoError(t, h.app.ProcessMessage(t.Context(), config, message, userID, "テストユーザー", "", isModerator, false, false))
				if bot.posts == posts && bot.bans == bans {
					assert.Equal(t, reads, h.reads)
				}
				return bot.posts > posts
			}

			assert.False(t, handled("user_a", "荒らしの発言", false))
			assert.False(t, handled("user_a", "!kick 1", false))
			assert.True(t, handled("user_b", "!kick 1", false), "ほかの人の発言は処理する")
			assert.True(t, handled("user_a", "!in min=abc", true), "モデレーターの発言は処理する")

			// 対象になったままの人がもう一度一致したら、ブロックを試み直し、その時点から数え直す。
			h.now = h.now.Add(recentBlockDuration - time.Second)
			assert.False(t, handled("user_a", "!in 荒らし", false))
			assert.Equal(t, 2, bot.bans)
			h.now = h.now.Add(recentBlockDuration - time.Second)
			assert.False(t, handled("user_a", "!kick 1", false))

			// 無視した発言では延ばさない。解除された人を、長く締め出さない。
			h.now = h.now.Add(time.Second)
			assert.True(t, handled("user_a", "!kick 1", false))
		})
	}
}

func TestRecentBlocks_ForgetsTheOldestWhenFull(t *testing.T) {
	var blocks recentBlocks
	start := time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)
	for i := range maxRecentBlocks + 1 {
		blocks.add(fmt.Sprintf("user_%d", i), start.Add(time.Duration(i)*time.Millisecond))
	}

	assert.Len(t, blocks.until, maxRecentBlocks)
	now := start.Add(time.Minute)
	assert.False(t, blocks.contains("user_0", now))
	assert.True(t, blocks.contains("user_1", now))
	assert.True(t, blocks.contains(fmt.Sprintf("user_%d", maxRecentBlocks), now))
}
