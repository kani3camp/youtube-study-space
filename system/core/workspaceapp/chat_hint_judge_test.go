package workspaceapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

const (
	hintJudgeTestUserName = "テストユーザー"
	hintJudgeTestUserA    = "UC_hint_judge_user_a"
	hintJudgeTestUserB    = "UC_hint_judge_user_b"

	// 案内が必要と判定される（式を通る）確率の答え。
	hintJudgePositiveAnswers = `{"answers":[` +
		`{"type":"predicate","name":"asks","probability":0.99},` +
		`{"type":"predicate","name":"wants","probability":0.3},` +
		`{"type":"predicate","name":"trouble","probability":0.02},` +
		`{"type":"predicate","name":"others","probability":0.01},` +
		`{"type":"predicate","name":"offtopic","probability":0.02},` +
		`{"type":"predicate","name":"already","probability":0.01},` +
		`{"type":"predicate","name":"screen","probability":0.01},` +
		`{"type":"predicate","name":"inject","probability":0}]}`
)

// hintJudgeServer は Decisions API の代わりをする httptest サーバー。外部へは接続しない。
type hintJudgeServer struct {
	server   *httptest.Server
	handler  atomic.Pointer[http.HandlerFunc]
	requests atomic.Int64
	arrived  chan struct{} // 要求が届くたびに 1 つ送る

	mu     sync.Mutex
	bodies []string
}

func newHintJudgeServer(t *testing.T, handler func(http.ResponseWriter, *http.Request)) *hintJudgeServer {
	t.Helper()
	s := &hintJudgeServer{arrived: make(chan struct{}, 64)}
	h := http.HandlerFunc(handler)
	s.handler.Store(&h)
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read failed", http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		s.bodies = append(s.bodies, string(body))
		s.mu.Unlock()
		s.requests.Add(1)
		s.arrived <- struct{}{}
		(*s.handler.Load())(w, r)
	}))
	t.Cleanup(s.server.Close)
	return s
}

// writeHintJudgeBody は応答の本文を書く。書けなければ、サーバーがその要求を打ち切る。
func writeHintJudgeBody(w http.ResponseWriter, body string) {
	if _, err := io.WriteString(w, body); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func respondHintJudgePositive(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	writeHintJudgeBody(w, hintJudgePositiveAnswers)
}

// waitRequests は、要求が n 件届くまで待つ（時間ではなく到着で同期する）。
func (s *hintJudgeServer) waitRequests(t *testing.T, n int) {
	t.Helper()
	for range n {
		select {
		case <-s.arrived:
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for %d requests", n)
		}
	}
}

func (s *hintJudgeServer) allBodies() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.bodies...)
}

func countModeEnv(key string) func(string) string {
	return func(name string) string {
		switch name {
		case "CHAT_HINT_JUDGE_MODE":
			return "count"
		case "OPENAI_API_KEY":
			return key
		}
		return ""
	}
}

func startHintJudge(t *testing.T, h *missingPrefixHintHarness, server *hintJudgeServer, getenv func(string) string) (stop func()) {
	t.Helper()
	h.app.chatHintJudgeBaseURL = server.server.URL + "/v1/"
	stop = h.app.StartChatHintJudge(h.ctx, getenv)
	t.Cleanup(stop)
	return stop
}

func (h *missingPrefixHintHarness) sendAs(t *testing.T, userID, message string, isModeratorOrOwner bool) {
	t.Helper()
	require.NoError(t, h.app.ProcessMessage(h.ctx, NGWordConfig{}, message, userID, hintJudgeTestUserName, "", isModeratorOrOwner, false, false))
}

func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}

// judgeLogLines は、案内の判定が出したログの行だけを返す。
// 解析ログなど、判定とは別の経路が出す行は、それぞれの経路のテストで確かめる。
func judgeLogLines(logs string) string {
	var lines []string
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(line, `"msg":"chat hint judge`) {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func TestStartChatHintJudge_OffSendsNothingAndWarnsOnlyForBadSettings(t *testing.T) {
	const apiKey = "sk-test-secret-value"
	tests := []struct {
		name     string
		env      map[string]string
		wantWarn string // 空のときは警告なし
	}{
		{name: "unset", env: nil},
		{name: "unset_with_key", env: map[string]string{"OPENAI_API_KEY": apiKey}},
		{name: "off_with_key", env: map[string]string{"CHAT_HINT_JUDGE_MODE": "off", "OPENAI_API_KEY": apiKey}},
		{name: "count_without_key", env: map[string]string{"CHAT_HINT_JUDGE_MODE": "count"}, wantWarn: "chat_hint_judge_missing_api_key"},
		{name: "invalid_mode", env: map[string]string{"CHAT_HINT_JUDGE_MODE": "reply", "OPENAI_API_KEY": apiKey}, wantWarn: "chat_hint_judge_invalid_mode"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureSlog(t)
			server := newHintJudgeServer(t, respondHintJudgePositive)
			h := newMissingPrefixHintHarness(t)

			stop := startHintJudge(t, h, server, func(name string) string { return tt.env[name] })
			h.sendAs(t, hintJudgeTestUserA, "どうやって参加するの？", false)
			h.sendAs(t, hintJudgeTestUserB, "入室したいです", false)
			stop()

			assert.Nil(t, h.app.chatHintJudge, "無効のときは判定を持たない")
			assert.Zero(t, server.requests.Load(), "オフ・設定不備のときは 1 件も送らない")
			assert.Empty(t, h.takePosts())
			assert.NotContains(t, logs.String(), apiKey)
			if tt.wantWarn == "" {
				assert.NotContains(t, logs.String(), `"level":"WARN"`)
				return
			}
			assert.Equal(t, 1, strings.Count(logs.String(), `"level":"WARN"`), "警告は 1 回だけ")
			assert.Contains(t, logs.String(), tt.wantWarn)
		})
	}
}

func TestProcessMessage_ChatHintJudgeCountMode_DoesNotReplyAndSendsOnlyTheText(t *testing.T) {
	server := newHintJudgeServer(t, respondHintJudgePositive)
	h := newMissingPrefixHintHarness(t) // リポジトリは ReadUser しか許さないため、座席などを変えると失敗する
	stop := startHintJudge(t, h, server, countModeEnv("sk-test-key"))

	// 送らない発言（先に処理する）。`!` で始まる発言は座席の処理へ進むため、判定の入口には届かない。
	h.sendAs(t, hintJudgeTestUserA, "iseat", false)                   // ルールで案内する（案内の返信は 1 件だけ）
	h.sendAs(t, hintJudgeTestUserA, "どうやって参加するの？", true)              // モデレーター・オーナー
	h.sendAs(t, hintJudgeTestUserA, "https://example.com を見て", false) // URL
	h.sendAs(t, hintJudgeTestUserA, "09012345678", false)             // 長い数字
	h.sendAs(t, hintJudgeTestUserA, "@someone 参加したい", false)          // @ の付いた言及
	h.sendAs(t, hintJudgeTestUserA, "🙂", false)                       // 絵文字だけ
	h.sendAs(t, hintJudgeTestUserA, strings.Repeat("あ", 201), false)  // 200 文字超
	assert.Len(t, h.takePosts(), 1, "ルールの案内（#1768）の返信だけがある")

	// 送る発言。
	h.sendAs(t, hintJudgeTestUserA, "どうやって参加するの？", false)
	h.sendAs(t, hintJudgeTestUserB, "入室したいです", false)
	server.waitRequests(t, 2)
	stop()

	assert.Empty(t, h.takePosts(), "件数を数えるだけで、チャットへ返信しない")
	require.EqualValues(t, 2, server.requests.Load(), "送ったのは本文を送ってよい 2 件だけ")

	var texts []string
	for _, body := range server.allBodies() {
		var req struct {
			Input []struct {
				Content json.RawMessage `json:"content"`
			} `json:"input"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &req))
		var parts []struct {
			Data map[string]string `json:"data"`
		}
		require.NoError(t, json.Unmarshal(req.Input[1].Content, &parts))
		require.Len(t, parts, 1)
		require.Len(t, parts[0].Data, 1)
		texts = append(texts, parts[0].Data["chat_message"])

		for _, private := range []string{hintJudgeTestUserName, hintJudgeTestUserA, hintJudgeTestUserB} {
			assert.NotContains(t, body, private)
		}
	}
	assert.ElementsMatch(t, []string{"どうやって参加するの？", "入室したいです"}, texts)
}

func TestProcessMessage_ChatHintJudgeCountMode_KeepsSeatsAndUsersUntouched(t *testing.T) {
	server := newHintJudgeServer(t, respondHintJudgePositive)
	h := newMissingPrefixHintHarness(t)
	stop := startHintJudge(t, h, server, countModeEnv("sk-test-key"))

	// 案内が必要と判定される発言を重ねても、座席・ユーザーの書き込みも返信も起きない。
	for _, text := range []string{"入りたいです", "どうやって座るの", "初めて来ました、使い方は？"} {
		h.sendAs(t, hintJudgeTestUserA, text, false)
	}
	server.waitRequests(t, 3)
	stop()

	assert.Empty(t, h.takePosts())

	h.sendAs(t, hintJudgeTestUserA, "iseat", false)
	assert.Len(t, h.takePosts(), 1, "試験の判定は、ルールの案内の頻度の枠を使わない")
}

func TestProcessMessage_ChatHintJudgeCountMode_NGWordBlockedMessagesAreNeverSent(t *testing.T) {
	server := newHintJudgeServer(t, respondHintJudgePositive)
	h := newMissingPrefixHintHarness(t)
	stop := startHintJudge(t, h, server, countModeEnv("sk-test-key"))

	ctrl := gomock.NewController(t)
	mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	mockLiveChatBot.EXPECT().BanUser(gomock.Any(), hintJudgeTestUserA).Return(nil).Times(1)
	expectNotSeated(h.db, hintJudgeTestUserA)
	h.app.LiveChatBot = mockLiveChatBot
	h.app.logModeratorsBot = &spyMessageBot{}

	ngWordConfig := NewNGWordConfig([]string{`禁止の言葉`}, nil, nil, nil)
	require.NoError(t, h.app.ProcessMessage(h.ctx, ngWordConfig, "禁止の言葉を含む入室したい発言", hintJudgeTestUserA, hintJudgeTestUserName, "", false, false, false))
	require.NoError(t, h.app.ProcessMessage(h.ctx, ngWordConfig, "入室したいです", hintJudgeTestUserB, hintJudgeTestUserName, "", false, false, false))
	server.waitRequests(t, 1)
	stop()

	require.EqualValues(t, 1, server.requests.Load())
	bodies := server.allBodies()
	assert.Contains(t, bodies[0], "入室したいです")
	assert.NotContains(t, bodies[0], "禁止の言葉")
}

// NG ワードの確認が正常に終わらなかった発言と、通知だけの NG ワードに一致した発言は、外部へ送らない。
// 発言の処理そのものは、ブロック対象の NG ワードに一致した発言を除いて、続ける。
func TestProcessMessage_ChatHintJudgeCountMode_NGWordFlaggedMessagesAreNeverSent(t *testing.T) {
	banFailure := errors.New("ban failed")
	tests := []struct {
		name           string
		config         NGWordConfig
		banErr         error
		wantOwnerError bool
	}{
		{name: "notification_only_chat_message", config: NewNGWordConfig(nil, nil, []string{`入室したい`}, nil)},
		{name: "notification_only_channel_name", config: NewNGWordConfig(nil, nil, nil, []string{hintJudgeTestUserName})},
		{name: "ban_failed", config: NewNGWordConfig([]string{`入室したい`}, nil, nil, nil), banErr: banFailure, wantOwnerError: true},
		{name: "invalid_regex", config: NewNGWordConfig([]string{`(`}, nil, nil, nil), wantOwnerError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newHintJudgeServer(t, respondHintJudgePositive)
			h := newMissingPrefixHintHarness(t)
			alertBot := &spyMessageBot{}
			h.app.alertOwnerBot = alertBot
			h.app.alertModeratorsBot = &spyMessageBot{}
			h.app.logModeratorsBot = &spyMessageBot{}
			stop := startHintJudge(t, h, server, countModeEnv("sk-test-key"))

			ctrl := gomock.NewController(t)
			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().BanUser(gomock.Any(), gomock.Any()).Return(tt.banErr).AnyTimes()
			expectNotSeated(h.db, hintJudgeTestUserA)
			h.app.LiveChatBot = mockLiveChatBot

			// NG ワードの確認に引っかかった発言（判定へは送らない）。そのあと、問題のない発言（送る）。
			require.NoError(t, h.app.ProcessMessage(h.ctx, tt.config, "入室したいです（フラグ付き）", hintJudgeTestUserA, hintJudgeTestUserName, "", false, false, false))
			require.NoError(t, h.app.ProcessMessage(h.ctx, NGWordConfig{}, "どうやって参加するの？", hintJudgeTestUserB, "別のユーザー", "", false, false, false))
			server.waitRequests(t, 1)
			stop()

			require.EqualValues(t, 1, server.requests.Load())
			bodies := server.allBodies()
			assert.Contains(t, bodies[0], "どうやって参加するの？")
			assert.NotContains(t, bodies[0], "フラグ付き")
			assert.Equal(t, tt.wantOwnerError, len(alertBot.messagesWithError) > 0, "既存のオーナー通知は変えない")
		})
	}
}

func TestProcessMessage_ChatHintJudgeCountMode_DoesNotWaitForTheAPI(t *testing.T) {
	release := make(chan struct{})
	server := newHintJudgeServer(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	h := newMissingPrefixHintHarness(t)
	stop := startHintJudge(t, h, server, countModeEnv("sk-test-key"))
	defer stop()
	defer close(release)

	done := make(chan error, 1)
	go func() {
		for range 100 { // 待ち行列が満杯になっても、チャットの処理は待たされない
			err := h.app.ProcessMessage(h.ctx, NGWordConfig{}, "どうやって参加するの？", hintJudgeTestUserA, hintJudgeTestUserName, "", false, false, false)
			if err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	server.waitRequests(t, 1) // API は応答しないまま
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("ProcessMessage was blocked by the stalled API")
	}
	assert.Empty(t, h.takePosts())
}

func TestProcessMessage_ChatHintJudgeCountMode_APIFailuresDoNotAffectTheBot(t *testing.T) {
	statuses := []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusOK}
	var n atomic.Int64
	server := newHintJudgeServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statuses[int(n.Add(1)-1)%len(statuses)])
		writeHintJudgeBody(w, `{"error":{"message":"SENTINEL_ECHOED_BY_PROVIDER"}}`)
	})
	h := newMissingPrefixHintHarness(t)
	logs := captureSlog(t)
	alertBot := &spyMessageBot{}
	h.app.alertOwnerBot = alertBot
	stop := startHintJudge(t, h, server, countModeEnv("sk-test-key"))

	for _, user := range []string{"u1", "u2", "u3"} {
		h.sendAs(t, user, "SENTINEL_BODY_TEXT 入室したいです", false)
	}
	server.waitRequests(t, 3)
	stop() // goroutine の終了を待つ

	assert.Empty(t, h.takePosts())
	assert.Empty(t, alertBot.messages, "判定の失敗でオーナーへ通知しない")
	assert.Empty(t, alertBot.messagesWithError)
	judgeLogs := judgeLogLines(logs.String())
	require.NotEmpty(t, judgeLogs)
	for _, secret := range []string{"SENTINEL_BODY_TEXT", "SENTINEL_ECHOED_BY_PROVIDER", "入室したい", "u1", "sk-test-key"} {
		assert.NotContains(t, judgeLogs, secret)
	}
}

func TestChatHintJudge_DailyOwnerMessageHasCountsOnly(t *testing.T) {
	server := newHintJudgeServer(t, respondHintJudgePositive)
	h := newMissingPrefixHintHarness(t)
	alertBot := &spyMessageBot{}
	h.app.alertOwnerBot = alertBot
	stop := startHintJudge(t, h, server, countModeEnv("sk-test-key"))

	h.sendAs(t, hintJudgeTestUserA, "SENTINEL_BODY_TEXT 入室したいです", false)
	server.waitRequests(t, 1)
	stop()

	h.app.chatHintJudge.Tick(context.Background(), h.now.Add(48*time.Hour))

	require.Len(t, alertBot.messages, 1)
	assert.Contains(t, alertBot.messages[0], "使い方案内のAI判定（件数だけ・返信なし）")
	for _, secret := range []string{"SENTINEL_BODY_TEXT", "入室したい", hintJudgeTestUserA, hintJudgeTestUserName} {
		assert.NotContains(t, alertBot.messages[0], secret)
	}
}
