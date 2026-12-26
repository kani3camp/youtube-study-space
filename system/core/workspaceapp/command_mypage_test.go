package workspaceapp

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/youtubebot"
)

const (
	testMyPageBaseURL = "https://example.com/"
	testMyPageURL     = "https://example.com/?utm_source=youtube&utm_medium=live_chat&utm_campaign=mypage&utm_content=bot_command"
	testMyPageReply   = "@テストユーザー さん、マイページはこちらです📊 " + testMyPageURL
)

var myPageCommandInputs = []string{"!app", "!mypage", "!page", "!my page", "!APP", "！app"}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

func TestProcessMessage_MyPage_RepliesWithEntryURLForEveryAlias(t *testing.T) {
	for _, input := range myPageCommandInputs {
		t.Run(input, func(t *testing.T) {
			h := newMissingPrefixHintHarness(t)
			h.app.ConfigureMyPageEntryURL(h.ctx, testMyPageBaseURL)

			// Repository は ReadUser だけを許可しているため、座席・利用者・作業時間への書き込みや
			// 入室状況の確認をすると gomock が失敗する。入室していない人でも使える。
			h.send(t, "user_a", input)

			assert.Equal(t, []string{testMyPageReply}, h.takePosts())
		})
	}
}

func TestProcessMessage_MyPage_ReplyHasNoUserSpecificValues(t *testing.T) {
	h := newMissingPrefixHintHarness(t)
	h.app.ConfigureMyPageEntryURL(h.ctx, testMyPageBaseURL)

	h.send(t, "UC_secret_channel_id", "!app")
	h.send(t, "UC_another_channel_id", "!app")

	posts := h.takePosts()
	require.Len(t, posts, 2)
	assert.Equal(t, strings.TrimPrefix(posts[0], "@テストユーザー さん、"), strings.TrimPrefix(posts[1], "@テストユーザー さん、"))
	for _, post := range posts {
		assert.NotContains(t, post, "UC_")
	}
}

// 返信の頻度は !info や !rank と同じく制限しない。
func TestProcessMessage_MyPage_DoesNotRateLimit(t *testing.T) {
	h := newMissingPrefixHintHarness(t)
	h.app.ConfigureMyPageEntryURL(h.ctx, testMyPageBaseURL)

	h.send(t, "user_a", "!app")
	h.send(t, "user_a", "!page")
	h.send(t, "user_b", "!mypage")

	assert.Equal(t, []string{testMyPageReply, testMyPageReply, testMyPageReply}, h.takePosts())
}

func TestProcessMessage_MyPage_LongDisplayNameKeepsURLInOneMessage(t *testing.T) {
	h := newMissingPrefixHintHarness(t)
	h.app.ConfigureMyPageEntryURL(h.ctx, testMyPageBaseURL)
	h.app.ProcessedUserDisplayName = strings.Repeat("あ", 150)

	h.app.ReplyMyPageEntry(h.ctx)

	posts := h.takePosts()
	require.Len(t, posts, 1)
	assert.Equal(t, i18nmsg.CommandMyPageEntryAnonymous(testMyPageURL), posts[0])
	assert.LessOrEqual(t, utf8.RuneCountInString(posts[0]), youtubebot.MaxLiveChatMessageLength)
	assert.True(t, strings.HasSuffix(posts[0], testMyPageURL))
}

// 設定できる最長の入口 URL と、YouTube の表示名の上限（50文字）でも、URL を分割せずに1メッセージで返せる。
func TestProcessMessage_MyPage_LongestEntryURLFitsInOneMessage(t *testing.T) {
	h := newMissingPrefixHintHarness(t)
	longest := "https://example.com/" + strings.Repeat("a", 44)
	h.app.ConfigureMyPageEntryURL(h.ctx, longest)
	require.NotEmpty(t, h.app.myPageEntryURL)
	h.app.ProcessedUserDisplayName = strings.Repeat("あ", 50)

	h.app.ReplyMyPageEntry(h.ctx)

	posts := h.takePosts()
	require.Len(t, posts, 1)
	assert.LessOrEqual(t, utf8.RuneCountInString(posts[0]), youtubebot.MaxLiveChatMessageLength)
	assert.True(t, strings.HasSuffix(posts[0], h.app.myPageEntryURL))
}

// 未設定・空白・不正な値のときは、これらの発言に今までと同じく何も返さない。
func TestProcessMessage_MyPage_DisabledKeepsPreviousBehavior(t *testing.T) {
	disabledConfigs := map[string]func(h *missingPrefixHintHarness){
		"not_configured": func(*missingPrefixHintHarness) {},
		"empty":          func(h *missingPrefixHintHarness) { h.app.ConfigureMyPageEntryURL(h.ctx, "") },
		"whitespace":     func(h *missingPrefixHintHarness) { h.app.ConfigureMyPageEntryURL(h.ctx, "  ") },
		"http":           func(h *missingPrefixHintHarness) { h.app.ConfigureMyPageEntryURL(h.ctx, "http://example.com/") },
		"with_query":     func(h *missingPrefixHintHarness) { h.app.ConfigureMyPageEntryURL(h.ctx, "https://example.com/?a=b") },
		"with_user_info": func(h *missingPrefixHintHarness) { h.app.ConfigureMyPageEntryURL(h.ctx, "https://u:p@example.com/") },
		"with_fragment":  func(h *missingPrefixHintHarness) { h.app.ConfigureMyPageEntryURL(h.ctx, "https://example.com/#x") },
		"no_scheme":      func(h *missingPrefixHintHarness) { h.app.ConfigureMyPageEntryURL(h.ctx, "example.com") },
		"reconfigured_bad": func(h *missingPrefixHintHarness) {
			h.app.ConfigureMyPageEntryURL(h.ctx, testMyPageBaseURL)
			h.app.ConfigureMyPageEntryURL(h.ctx, "ftp://x")
		},
	}
	for name, configure := range disabledConfigs {
		t.Run(name, func(t *testing.T) {
			h := newMissingPrefixHintHarness(t)
			configure(h)
			require.Empty(t, h.app.myPageEntryURL)

			for _, input := range []string{"!app", "!mypage", "!page", "!APP", "!app please", "app", "mypage", "page", "iapp"} {
				h.send(t, "user_a", input)
			}
			assert.Empty(t, h.takePosts(), "コマンドの存在を見せない")

			// `!my page` は知らない項目を付けた `!my` と同じ案内になる。
			h.send(t, "user_a", "!my page")
			h.send(t, "user_a", "!my unknown")
			warn := i18nmsg.CommandOptionWarn("テストユーザー")
			assert.Equal(t, []string{warn, warn}, h.takePosts())
		})
	}
}

// 有効にしても、`!` の付け忘れの案内は app などには反応しない。
func TestProcessMessage_MyPage_EnabledDoesNotAddMissingPrefixHints(t *testing.T) {
	h := newMissingPrefixHintHarness(t)
	h.app.ConfigureMyPageEntryURL(h.ctx, testMyPageBaseURL)

	for _, input := range []string{"app", "mypage", "page", "my page", "iapp"} {
		h.send(t, "user_a", input)
	}

	assert.Empty(t, h.takePosts())

	// 案内の頻度制限も使っていないので、続く本来の付け忘れにはすぐ案内が出る。
	h.send(t, "user_a", "in")
	assert.Len(t, h.takePosts(), 1)
}

func TestConfigureMyPageEntryURL_Logging(t *testing.T) {
	t.Run("unset_logs_nothing", func(t *testing.T) {
		logs := captureLogs(t)
		h := newMissingPrefixHintHarness(t)

		h.app.ConfigureMyPageEntryURL(h.ctx, "")

		assert.Empty(t, logs.String())
		assert.Empty(t, h.app.myPageEntryURL)
	})

	t.Run("invalid_warns_once_without_the_value", func(t *testing.T) {
		logs := captureLogs(t)
		h := newMissingPrefixHintHarness(t)

		h.app.ConfigureMyPageEntryURL(h.ctx, "https://user:secret-token@example.com/?token=secret-token")

		out := logs.String()
		assert.Equal(t, 1, strings.Count(out, "\n"), "警告は1回だけ")
		assert.Contains(t, out, `"level":"WARN"`)
		assert.Contains(t, out, "MYPAGE_PUBLIC_ENTRY_URL")
		assert.NotContains(t, out, "secret-token")
		assert.NotContains(t, out, "example.com")
		assert.Empty(t, h.app.myPageEntryURL)
	})

	t.Run("valid_does_not_log_the_value", func(t *testing.T) {
		logs := captureLogs(t)
		h := newMissingPrefixHintHarness(t)

		h.app.ConfigureMyPageEntryURL(context.Background(), testMyPageBaseURL)

		assert.NotContains(t, logs.String(), "example.com")
		assert.Equal(t, testMyPageURL, h.app.myPageEntryURL)
	})

	t.Run("valid_command_does_not_log_the_url_beyond_the_chat_post", func(t *testing.T) {
		h := newMissingPrefixHintHarness(t)
		h.app.ConfigureMyPageEntryURL(h.ctx, testMyPageBaseURL)
		logs := captureLogs(t)

		h.send(t, "user_a", "!app")

		assert.NotContains(t, logs.String(), "utm_")
	})
}

// 項目を付けない `!my` にだけ、記録の見方と設定の変え方を案内する。
func TestProcessMessage_MyWithoutArgsRepliesGuide(t *testing.T) {
	const guide = "@テストユーザー さん、記録を見るときは「!info」、設定（ふだんの作業時間など）を変えるときは「!my min 60」のように送ってください📊"
	warn := "@テストユーザー さん、オプションが正しく指定されているか確認してください🙏"
	for message, want := range map[string]string{
		"!my":     guide,
		"！ＭＹ":     "",
		"！my　":    guide,
		"! MY":    guide,
		"!my foo": warn,
		"!my 60":  warn,
	} {
		t.Run(message, func(t *testing.T) {
			h := newMissingPrefixHintHarness(t)

			h.send(t, "user_a", message)

			if want == "" {
				assert.Empty(t, h.takePosts())
				return
			}
			assert.Equal(t, []string{want}, h.takePosts())
			assert.LessOrEqual(t, utf8.RuneCountInString(want)+100, youtubebot.MaxLiveChatMessageLength, "長い表示名でも1投稿に収まる")
		})
	}
}
