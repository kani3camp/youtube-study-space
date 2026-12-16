package workspaceapp

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"app.modules/core/i18n"
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

const testBotChannelID = "bot_channel_id"

// missingPrefixHintHarness は ProcessMessage を通して案内を検証するための最小の App。
// Repository は登録済みユーザーの読み取り（ReadUser）だけを許可するため、
// 座席・ユーザーの書き込みなどそれ以外の呼び出しは gomock が失敗として検出する。
type missingPrefixHintHarness struct {
	app   *WorkspaceApp
	now   time.Time
	posts []string
	ctx   context.Context
}

func newMissingPrefixHintHarness(t *testing.T) *missingPrefixHintHarness {
	t.Helper()
	require.NoError(t, i18n.LoadLocaleFolderFS())

	ctrl := gomock.NewController(t)
	h := &missingPrefixHintHarness{
		now: time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation()),
		ctx: context.Background(),
	}

	mockDB := mock_repository.NewMockRepository(ctrl)
	mockDB.EXPECT().FirestoreClient().Return(retryingDBClient(ctrl, 1, nil)).AnyTimes()
	mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), gomock.Any()).Return(repository.UserDoc{}, nil).AnyTimes()

	mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, message string) error {
			h.posts = append(h.posts, message)
			return nil
		}).AnyTimes()

	h.app = &WorkspaceApp{
		Configs: &Configs{
			Constants: repository.ConstantsConfigDoc{
				MinWorkTimeMin: 10,
				MaxWorkTimeMin: 360,
			},
			LiveChatBotChannelID: testBotChannelID,
		},
		Repository:    mockDB,
		LiveChatBot:   mockLiveChatBot,
		alertOwnerBot: &spyMessageBot{},
		nowFunc:       func() time.Time { return h.now },
	}
	return h
}

func (h *missingPrefixHintHarness) send(t *testing.T, userID, message string) {
	t.Helper()
	require.NoError(t, h.app.ProcessMessage(h.ctx, NGWordConfig{}, message, userID, "テストユーザー", "", false, false, false))
}

func (h *missingPrefixHintHarness) takePosts() []string {
	posts := h.posts
	h.posts = nil
	return posts
}

func TestProcessMessage_MissingPrefixHint_RepliesOnceWithoutRunningCommand(t *testing.T) {
	tests := []struct {
		name    string
		message string
		want    string
	}{
		{name: "i_seat", message: "iseat", want: "@テストユーザー さん、「!seat」のように、「!」から始めて入力してください✍️"},
		{name: "in_number", message: "in 117", want: "@テストユーザー さん、席を選ぶなら「!117」、席をおまかせにするなら「!in」と入力してください🪑"},
		{name: "in_full_width_digits_and_space", message: "in　１１７", want: "@テストユーザー さん、席を選ぶなら「!117」、席をおまかせにするなら「!in」と入力してください🪑"},
		{name: "full_width_latin_is_not_a_target", message: "ＩＮ　１１７", want: ""},
		{name: "more_number", message: "more 30", want: "@テストユーザー さん、「!more 30」のように、「!」から始めて入力してください✍️"},
		{name: "break_number", message: "Break 30", want: "@テストユーザー さん、「!break 30」のように、「!」から始めて入力してください✍️"},
		{name: "in_only", message: "in", want: "@テストユーザー さん、「!in」のように、「!」から始めて入力してください✍️"},
		{name: "in_with_options", message: "in work=簿記 min=45", want: "@テストユーザー さん、「!in work …」のように、「!」から始めて入力してください✍️"},
		{name: "order_number", message: "order 3", want: "@テストユーザー さん、「!order 3」のように、「!」から始めて入力してください✍️"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newMissingPrefixHintHarness(t)

			h.send(t, "user_a", tt.message)

			if tt.want == "" {
				assert.Empty(t, h.takePosts())
				return
			}
			assert.Equal(t, []string{tt.want}, h.takePosts())
		})
	}
}

func TestProcessMessage_MissingPrefixHint_DoesNotReactToOrdinaryChat(t *testing.T) {
	h := newMissingPrefixHintHarness(t)

	for i, message := range []string{
		"more", "clear", "chill",
		"in 10 min", "in Tokyo", "in order to pass", "more coffee", "break time", "order 3 pizzas",
		"I'm in", "iwork on math", "iPhone", "in 2026", "3", "🙂", "https://example.com/", "",
		"!iseat", // `!` 付きの間違いコマンドは従来どおり何も返さない
	} {
		// 全体の最短間隔に影響されず、各発言が単独で「反応しない」ことを確認するため、時刻を十分に進める。
		h.now = h.now.Add(time.Duration(i+1) * time.Hour)
		h.send(t, fmt.Sprintf("user_%d", i), message)
	}

	assert.Empty(t, h.takePosts())
}

func TestProcessMessage_MissingPrefixHint_RateLimit(t *testing.T) {
	h := newMissingPrefixHintHarness(t)
	const hintA = "@テストユーザー さん、席を選ぶなら「!117」、席をおまかせにするなら「!in」と入力してください🪑"
	const hintSeat = "@テストユーザー さん、「!seat」のように、「!」から始めて入力してください✍️"

	steps := []struct {
		after   time.Duration // 直前の発言からの経過時間
		userID  string
		message string
		want    []string
	}{
		{after: 0, userID: "user_a", message: "in 117", want: []string{hintA}},
		{after: 10 * time.Second, userID: "user_a", message: "iseat", want: nil},               // 同じ人・全体の間隔内
		{after: 21 * time.Second, userID: "user_a", message: "iseat", want: nil},               // 全体の間隔は過ぎたが、同じ人は10分以内
		{after: 0, userID: "user_b", message: "iseat", want: []string{hintSeat}},               // 別の人でも、全体の最短間隔（30秒）を過ぎていれば返す
		{after: 29 * time.Second, userID: "user_c", message: "iseat", want: nil},               // 別の人でも全体の最短間隔内は返さない
		{after: 1 * time.Second, userID: "user_c", message: "iseat", want: []string{hintSeat}}, // 返さなかった発言は枠を消費しない
		{after: 9 * time.Minute, userID: "user_a", message: "iseat", want: []string{hintSeat}}, // 最初の案内から10分以上たったので、同じ人にも返す
		{after: 5 * time.Second, userID: "user_a", message: "in 117", want: nil},               // 返した直後は再び10分間返さない
	}
	for i, step := range steps {
		h.now = h.now.Add(step.after)
		h.send(t, step.userID, step.message)
		assert.Equal(t, step.want, h.takePosts(), "step %d (%s %q at %s)", i, step.userID, step.message, h.now.Format(time.TimeOnly))
	}
}

func TestProcessMessage_MissingPrefixHint_UserIntervalIsTenMinutes(t *testing.T) {
	h := newMissingPrefixHintHarness(t)

	h.send(t, "user_a", "iseat")
	require.Len(t, h.takePosts(), 1)

	h.now = h.now.Add(10*time.Minute - time.Second)
	h.send(t, "user_a", "iseat")
	assert.Empty(t, h.takePosts(), "10分未満は返さない")

	h.now = h.now.Add(time.Second)
	h.send(t, "user_a", "iseat")
	assert.Len(t, h.takePosts(), 1, "10分たったら返す")
}

func TestProcessMessage_MissingPrefixHint_KeepsExistingCommandBehavior(t *testing.T) {
	h := newMissingPrefixHintHarness(t)

	// `!` 付きの本来のコマンドは、案内の枠を使わず従来どおり解析・検証される。
	h.send(t, "user_a", "!117 min=9999")
	h.send(t, "user_a", "！117 min=9999")
	want := "@テストユーザー さん、" + i18nmsg.ValidateInvalidWorkTimeRange(10, 360)
	assert.Equal(t, []string{want, want}, h.takePosts())

	// 案内の枠は、本来のコマンドでは消費されない。
	h.send(t, "user_a", "iseat")
	assert.Len(t, h.takePosts(), 1)
}

func TestProcessMessage_MissingPrefixHint_SkipsBotItself(t *testing.T) {
	h := newMissingPrefixHintHarness(t)

	h.send(t, testBotChannelID, "iseat")

	assert.Empty(t, h.takePosts())
	assert.True(t, h.app.missingPrefixHints.lastAny.IsZero(), "Bot 自身の発言は案内の枠を消費しない")
}

func TestProcessMessage_MissingPrefixHint_NGWordCheckRunsFirst(t *testing.T) {
	h := newMissingPrefixHintHarness(t)
	ctrl := gomock.NewController(t)
	mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	mockLiveChatBot.EXPECT().BanUser(gomock.Any(), "user_a").Return(nil).Times(1)
	logBot := &spyMessageBot{}
	h.app.LiveChatBot = mockLiveChatBot // PostMessage が呼ばれたら gomock が失敗する
	h.app.logModeratorsBot = logBot

	ngWordConfig := NewNGWordConfig([]string{`^in 117$`}, nil, nil, nil)
	err := h.app.ProcessMessage(h.ctx, ngWordConfig, "in 117", "user_a", "テストユーザー", "", false, false, false)

	require.NoError(t, err)
	assert.Len(t, logBot.messages, 1)
	assert.True(t, h.app.missingPrefixHints.lastAny.IsZero(), "禁止ワードでブロックした発言には案内しない")
}

func TestMissingPrefixHintLimiter_KeepsBoundedState(t *testing.T) {
	var limiter missingPrefixHintLimiter
	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)

	// 全体の最短間隔ちょうどで、毎回別の人が付け忘れ続ける。
	maxEntries := int(missingPrefixHintUserInterval/missingPrefixHintGlobalInterval) + 1
	for i := 0; i < 1000; i++ {
		now = now.Add(missingPrefixHintGlobalInterval)
		require.True(t, limiter.tryAcquire(fmt.Sprintf("user_%d", i), now))
		require.LessOrEqual(t, len(limiter.lastByUser), maxEntries)
	}
}

func TestMissingPrefixHintLimiter_RejectedAttemptDoesNotRecord(t *testing.T) {
	var limiter missingPrefixHintLimiter
	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)

	require.True(t, limiter.tryAcquire("user_a", now))
	require.False(t, limiter.tryAcquire("user_b", now.Add(time.Second)))

	assert.NotContains(t, limiter.lastByUser, "user_b")
	assert.Equal(t, now, limiter.lastAny)
}
