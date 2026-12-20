package workspaceapp

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

// commandRateHarness は ProcessMessage を通して連投の上限を調べるための App。
// 登録済みで、どの席にも座っていない利用者だけがいる。それ以外の読み書きは gomock が失敗にする。
type commandRateHarness struct {
	app        *WorkspaceApp
	now        time.Time
	posts      int
	reads      int
	owner      *spyMessageBot
	moderators *spyMessageBot
}

func newCommandRateHarness(t *testing.T) *commandRateHarness {
	t.Helper()
	require.NoError(t, i18n.LoadLocaleFolderFS())
	ctrl := gomock.NewController(t)
	h := &commandRateHarness{
		now:        time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation()),
		owner:      &spyMessageBot{},
		moderators: &spyMessageBot{},
	}
	mockDB := mock_repository.NewMockRepository(ctrl)
	mockDB.EXPECT().FirestoreClient().Return(retryingDBClient(ctrl, 1, nil)).AnyTimes()
	mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), gomock.Any()).
		Do(func(any, any, any) { h.reads++ }).Return(repository.UserDoc{}, nil).AnyTimes()
	mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Do(func(any, any, any, any) { h.reads++ }).
		Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
	liveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	liveChatBot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).
		Do(func(any, any) { h.posts++ }).Return(nil).AnyTimes()
	h.app = &WorkspaceApp{
		Configs:            &Configs{LiveChatBotChannelID: testBotChannelID},
		Repository:         mockDB,
		LiveChatBot:        liveChatBot,
		alertOwnerBot:      h.owner,
		alertModeratorsBot: h.moderators,
		nowFunc:            func() time.Time { return h.now },
	}
	return h
}

// send は発言を処理し、Bot が返信したかを返す。reads は Firestore を読んだ回数。
func (h *commandRateHarness) send(t *testing.T, userID, message string) (replied bool, reads int) {
	t.Helper()
	posts, readsBefore := h.posts, h.reads
	require.NoError(t, h.app.ProcessMessage(context.Background(), NGWordConfig{}, message, userID, "テストユーザー", "", false, false, false))
	return h.posts > posts, h.reads - readsBefore
}

func (h *commandRateHarness) assertAccepted(t *testing.T, userID, message string) {
	t.Helper()
	replied, _ := h.send(t, userID, message)
	assert.True(t, replied, "%q は処理される", message)
}

func (h *commandRateHarness) assertIgnored(t *testing.T, userID, message string) {
	t.Helper()
	replied, reads := h.send(t, userID, message)
	assert.False(t, replied, "%q は返信しない", message)
	assert.Zero(t, reads, "%q は Firestore を読まない", message)
}

// 一般の利用者の !kick は、権限がないという返信だけで終わる。返信の有無で、処理されたかを見分ける。
const rateTestCommand = "!kick 1"

func TestProcessMessage_CommandRateLimit_IgnoresOnlyTheExcess(t *testing.T) {
	h := newCommandRateHarness(t)

	for i := range generalCommandRate.burst {
		// 書き方を誤ったコマンドも、案内を返信するため同じ枠で数える。
		h.assertAccepted(t, "user_a", []string{rateTestCommand, "!in min abc"}[i%2])
	}
	h.assertIgnored(t, "user_a", rateTestCommand)
	h.assertIgnored(t, "user_a", "!in min abc")
	h.assertAccepted(t, "user_b", rateTestCommand)

	// 1分に1回ずつ戻る。無視した分は、戻りを遅らせない。
	h.now = h.now.Add(generalCommandRate.recovery)
	h.assertAccepted(t, "user_a", rateTestCommand)
	h.assertIgnored(t, "user_a", rateTestCommand)

	// 使わない時間が続けば、全部戻る。
	h.now = h.now.Add(time.Duration(generalCommandRate.burst) * generalCommandRate.recovery)
	for range generalCommandRate.burst {
		h.assertAccepted(t, "user_a", rateTestCommand)
	}
	h.assertIgnored(t, "user_a", rateTestCommand)
}

// ほかのコマンドを使い切っても、退室と通報はできる。
func TestProcessMessage_CommandRateLimit_OutAndReportHaveTheirOwnLimits(t *testing.T) {
	h := newCommandRateHarness(t)
	for range generalCommandRate.burst {
		h.assertAccepted(t, "user_a", rateTestCommand)
	}
	h.assertIgnored(t, "user_a", rateTestCommand)

	for range reportCommandRate.burst {
		h.assertAccepted(t, "user_a", "!report 困っています")
	}
	h.assertIgnored(t, "user_a", "!report 困っています")
	assert.Len(t, h.owner.messages, reportCommandRate.burst)
	assert.Len(t, h.moderators.messages, reportCommandRate.burst)

	for range outCommandRate.burst {
		h.assertAccepted(t, "user_a", "!out")
	}
	h.assertIgnored(t, "user_a", "!out")

	h.now = h.now.Add(time.Minute)
	h.assertAccepted(t, "user_a", "!out")
	h.assertIgnored(t, "user_a", "!report 困っています")
	h.now = h.now.Add(reportCommandRate.recovery)
	h.assertAccepted(t, "user_a", "!report 困っています")
}

// 普通の発言と知らないコマンドは数えず、上限を超えた人のものも、これまでどおりに扱う。
func TestProcessMessage_CommandRateLimit_DoesNotCountOrdinaryChat(t *testing.T) {
	h := newCommandRateHarness(t)
	for range 100 {
		for _, message := range []string{"こんにちは", "!すごい"} {
			_, reads := h.send(t, "user_a", message)
			assert.Equal(t, 1, reads)
		}
	}
	for range generalCommandRate.burst {
		h.assertAccepted(t, "user_a", rateTestCommand)
	}
	h.assertIgnored(t, "user_a", rateTestCommand)

	_, reads := h.send(t, "user_a", "こんにちは")
	assert.Equal(t, 1, reads)
}

func TestProcessMessage_CommandRateLimit_DoesNotApplyToModeratorsAndOwner(t *testing.T) {
	for _, role := range []string{"moderator", "owner"} {
		t.Run(role, func(t *testing.T) {
			h := newCommandRateHarness(t)
			const count = 50
			for range count {
				require.NoError(t, h.app.ProcessMessage(context.Background(), NGWordConfig{}, "!out", "user_a", "テストユーザー", "",
					role == "moderator", role == "owner", false))
			}
			assert.Equal(t, count, h.posts)
		})
	}
}

// 続いたときだけ、オーナーへ1通だけ知らせる。知らせには、表示名も発言も書かない。
func TestProcessMessage_CommandRateLimit_NotifiesOwnerOnce(t *testing.T) {
	h := newCommandRateHarness(t)
	spam := func(userID string, ignored int) {
		for range generalCommandRate.burst {
			h.assertAccepted(t, userID, rateTestCommand)
		}
		for range ignored {
			h.assertIgnored(t, userID, rateTestCommand)
		}
	}

	spam("user_a", rateLimitNoticeThreshold-1)
	assert.Empty(t, h.owner.messages, "少し超えただけでは知らせない")

	h.assertIgnored(t, "user_a", rateTestCommand)
	require.Len(t, h.owner.messages, 1)
	assert.Contains(t, h.owner.messages[0], "https://youtube.com/channel/user_a")
	assert.NotContains(t, h.owner.messages[0], "テストユーザー")
	assert.NotContains(t, h.owner.messages[0], "kick")

	// 別の人が続けても、すぐには知らせを増やさない。
	spam("user_b", rateLimitNoticeThreshold*2)
	assert.Len(t, h.owner.messages, 1)

	// 10秒おきに1日送り続けても、同じ人の知らせは増えない。
	for range 24 * 60 * 6 {
		h.now = h.now.Add(10 * time.Second)
		h.send(t, "user_a", rateTestCommand)
	}
	assert.Len(t, h.owner.messages, 1)

	// 落ち着いたあとで、また続いたときは知らせる。
	h.now = h.now.Add(time.Hour)
	spam("user_a", rateLimitNoticeThreshold)
	assert.Len(t, h.owner.messages, 2)
}

// 長く送り続けても、処理するのは最初の分と、1分に1回まで。
func TestCommandRateLimiter_BoundsSustainedUse(t *testing.T) {
	var limiter commandRateLimiter
	start := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	accepted := 0
	for elapsed := time.Duration(0); elapsed < 24*time.Hour; elapsed += 10 * time.Second {
		if allowed, _ := limiter.take("user_a", generalCommandRate, start.Add(elapsed)); allowed {
			accepted++
		}
	}
	assert.LessOrEqual(t, accepted, 24*60+generalCommandRate.burst)
}

func TestCommandRateLimiter_MemoryIsBounded(t *testing.T) {
	var limiter commandRateLimiter
	now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	for range generalCommandRate.burst {
		allowed, _ := limiter.take("heavy_user", generalCommandRate, now)
		require.True(t, allowed)
	}
	for i := range maxRateLimitEntries * 2 {
		allowed, _ := limiter.take(fmt.Sprintf("user_%d", i), generalCommandRate, now)
		require.True(t, allowed, "いっぱいでも、新しい人は止めない")
	}
	assert.Len(t, limiter.entries, maxRateLimitEntries)
	allowed, _ := limiter.take("heavy_user", generalCommandRate, now)
	assert.False(t, allowed, "数えている人の上限は、いっぱいになっても効く")

	// 回数が戻った人の分は消える。
	allowed, _ = limiter.take("late_user", generalCommandRate, now.Add(time.Hour))
	assert.True(t, allowed)
	assert.Len(t, limiter.entries, 1)
}
