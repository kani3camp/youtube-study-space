package hintjudge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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

	"app.modules/core/timeutil"
)

const (
	privateText   = "SENTINEL_BODY_TEXT 参加したいです"
	privateUserID = "UC_SENTINEL_USER_ID"
)

var (
	positiveProbs = probs(.99, .3, .02, .01, .02, .01, .01, 0)
	negativeProbs = probs(.02, .01, .01, .01, .9, .02, .05, 0)
)

// fakeClock は注入する時計。sleep せず、テストが進める。
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, time.December, 16, 10, 0, 0, 0, timeutil.JapanLocation())}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

type recordedRequest struct {
	path   string
	header http.Header
	body   []byte
}

// fakeAPI は Decisions API の代わりをする httptest サーバー。外部へは接続しない。
type fakeAPI struct {
	server   *httptest.Server
	handler  atomic.Pointer[apiHandler]
	requests atomic.Int64

	mu       sync.Mutex
	recorded []recordedRequest
}

// apiHandler は、n 件目の要求に応えるハンドラー。
type apiHandler = func(w http.ResponseWriter, r *http.Request, n int)

func newFakeAPI(t *testing.T, handler apiHandler) *fakeAPI {
	t.Helper()
	api := &fakeAPI{}
	api.setHandler(handler)
	api.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read failed", http.StatusInternalServerError)
			return
		}
		api.mu.Lock()
		api.recorded = append(api.recorded, recordedRequest{path: r.URL.Path, header: r.Header.Clone(), body: body})
		api.mu.Unlock()
		n := int(api.requests.Add(1))
		(*api.handler.Load())(w, r, n)
	}))
	t.Cleanup(api.server.Close)
	return api
}

func (a *fakeAPI) setHandler(handler apiHandler) { a.handler.Store(&handler) }

// writeBody は応答の本文を書く。書けなければ、サーバーがその要求を打ち切る。
func writeBody(w http.ResponseWriter, body string) {
	if _, err := io.WriteString(w, body); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func (a *fakeAPI) baseURL() string { return a.server.URL + "/v1/" }

func (a *fakeAPI) records() []recordedRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]recordedRequest(nil), a.recorded...)
}

func answerBody(p map[string]float64) string {
	type answer struct {
		Type        string   `json:"type"`
		Name        string   `json:"name"`
		Probability *float64 `json:"probability,omitempty"`
	}
	var answers []answer
	for _, q := range questions {
		if v, ok := p[q.name]; ok {
			answers = append(answers, answer{Type: "predicate", Name: q.name, Probability: &v})
		}
	}
	b, err := json.Marshal(map[string]any{"answers": answers, "model": model})
	if err != nil {
		panic(err)
	}
	return string(b)
}

func respondWith(p map[string]float64) func(http.ResponseWriter, *http.Request, int) {
	return func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.Header().Set("Content-Type", "application/json")
		writeBody(w, answerBody(p))
	}
}

func respondStatus(status int, body string) func(http.ResponseWriter, *http.Request, int) {
	return func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		writeBody(w, body)
	}
}

// harness は Judge と、テストが観測する出力（ログ・オーナー通知）をまとめたもの。
type harness struct {
	judge *Judge
	clock *fakeClock
	api   *fakeAPI
	logs  *syncBuffer
	owner *ownerInbox
	stop  func()
}

type ownerInbox struct {
	mu       sync.Mutex
	messages []string
}

func (o *ownerInbox) send(_ context.Context, message string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.messages = append(o.messages, message)
}

func (o *ownerInbox) all() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.messages...)
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n, err := b.buf.Write(p)
	if err != nil {
		return n, fmt.Errorf("write to buffer: %w", err)
	}
	return n, nil
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newHarness(t *testing.T, api *fakeAPI, mutate func(*Config)) *harness {
	t.Helper()
	h := &harness{clock: newFakeClock(), api: api, owner: &ownerInbox{}, logs: &syncBuffer{}}
	cfg := Config{
		APIKey:         "test-key",
		BaseURL:        api.baseURL(),
		Logger:         slog.New(slog.NewJSONHandler(h.logs, nil)),
		Now:            h.clock.Now,
		NotifyOwner:    h.owner.send,
		RequestTimeout: 5 * time.Second,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	h.judge = New(cfg)
	h.stop = h.judge.Start(context.Background())
	t.Cleanup(h.stop)
	return h
}

// submit は発言を渡し、非同期の判定が終わるまで待つ。
func (h *harness) submit(msg Message) {
	h.judge.Submit(msg)
	h.judge.inflight.Wait()
}

func ordinary(text, sender string) Message {
	return Message{Text: text, SenderKey: sender}
}

// daily は 1 日分の集計を取り出す（取り出すと空に戻る）。
func (h *harness) daily() Summary { return h.judge.daily.take() }

func TestJudge_SendsOnlyTheMessageText(t *testing.T) {
	api := newFakeAPI(t, respondWith(negativeProbs))
	h := newHarness(t, api, nil)

	h.submit(Message{Text: privateText, SenderKey: privateUserID})

	records := api.records()
	require.Len(t, records, 1)
	assert.Equal(t, "/v1/decisions", records[0].path)
	assert.Equal(t, "Bearer test-key", records[0].header.Get("Authorization"))

	var body map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(records[0].body, &body))
	assert.ElementsMatch(t, []string{"model", "input", "questions"}, mapKeys(body),
		"`store` に当たる設定はなく、利用者を表す safety_identifier などの任意項目も送らない")

	var input []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	require.NoError(t, json.Unmarshal(body["input"], &input))
	require.Len(t, input, 2)
	assert.Equal(t, "developer", input[0].Role)
	assert.JSONEq(t, `"`+contextInstruction+`"`, string(input[0].Content))
	assert.Equal(t, "user", input[1].Role)
	assert.JSONEq(t, `[{"type":"input_json","data":{"chat_message":"`+privateText+`"}}]`, string(input[1].Content))

	var asked []struct {
		Type, Name, Instructions string
	}
	require.NoError(t, json.Unmarshal(body["questions"], &asked))
	require.Len(t, asked, len(questions))
	for i, q := range questions {
		assert.Equal(t, "predicate", asked[i].Type)
		assert.Equal(t, q.name, asked[i].Name)
		assert.Equal(t, q.instructions, asked[i].Instructions)
	}

	// 利用者を特定できる値は、本文にも見出しにも現れない。
	assert.NotContains(t, string(records[0].body), privateUserID)
	for name, values := range records[0].header {
		assert.NotContains(t, strings.Join(values, ","), privateUserID, name)
	}
}

func mapKeys(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func TestJudge_NeverSendsExcludedMessages(t *testing.T) {
	api := newFakeAPI(t, respondWith(positiveProbs))
	h := newHarness(t, api, nil)

	excluded := []Message{
		{Text: "!in"},
		{Text: "！in"},
		{Text: "/in"},
		{Text: "iseat", GuidedByRule: true},
		{Text: "in 117", GuidedByRule: true},
		{Text: "参加したいです", IsModeratorOrOwner: true},
		{Text: "参加したいです", IsBot: true},
		{Text: ""},
		{Text: "🙂"},
		{Text: strings.Repeat("あ", 201)},
		{Text: "https://example.com/ を見て"},
		{Text: "taro@example.org"},
		{Text: "@someone 参加したい"},
		{Text: "09012345678"},
	}
	for _, msg := range excluded {
		msg.SenderKey = privateUserID
		h.submit(msg)
	}

	assert.Zero(t, api.requests.Load(), "除外する発言は 1 件も送らない")
	summary := h.daily()
	assert.Zero(t, summary.Sent)
	assert.Equal(t, len(excluded), summary.SkippedTotal())
	assert.Equal(t, map[SkipReason]int{
		SkipCommandPrefix: 3, SkipRuleHint: 2, SkipModeratorOrOwner: 1, SkipBot: 1,
		SkipEmpty: 2, SkipTooLong: 1, SkipSensitive: 4,
	}, summary.Skipped)
}

func TestJudge_CountsGuidanceAndAppliesTheReplyLimits(t *testing.T) {
	var positive atomic.Bool
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, n int) {
		p := negativeProbs
		if positive.Load() {
			p = positiveProbs
		}
		respondWith(p)(w, r, n)
	})
	h := newHarness(t, api, nil)

	// 案内が不要と判定された発言は、判定済みだが案内の対象には数えない。
	h.submit(ordinary("今日はいい天気ですね", "user_a"))

	positive.Store(true)
	h.submit(ordinary("どうやって参加するの", "user_a")) // 案内したはずの 1 件目
	h.clock.Advance(10 * time.Second)
	h.submit(ordinary("どうやって参加するの", "user_b")) // 全体で 30 秒以内
	h.clock.Advance(21 * time.Second)
	h.submit(ordinary("どうやって参加するの", "user_b")) // 案内したはずの 2 件目
	h.clock.Advance(5 * time.Minute)
	h.submit(ordinary("どうやって参加するの", "user_a")) // 同じ人は 10 分以内
	h.clock.Advance(5 * time.Minute)
	h.submit(ordinary("どうやって参加するの", "user_a")) // 案内したはずの 3 件目（10 分と 31 秒後）

	summary := h.daily()
	assert.Equal(t, 6, summary.Sent)
	assert.Equal(t, 6, summary.Judged)
	assert.Equal(t, 5, summary.NeedsGuidance)
	assert.Equal(t, 3, summary.WouldReply)
}

func TestJudge_ReplyLimiterForgetsUsersAfterTheInterval(t *testing.T) {
	var l replyLimiter
	now := newFakeClock().Now()
	for i := range 100 {
		require.True(t, l.tryAcquire("user_"+strings.Repeat("x", i), now))
		now = now.Add(ReplyGlobalInterval)
	}
	assert.LessOrEqual(t, len(l.lastByUser), int(ReplyUserInterval/ReplyGlobalInterval)+1)
}

func TestJudge_UndecidableResponsesAreCountedAndDoNotPause(t *testing.T) {
	missingOne := probs(.99, .3, .02, .01, .02, .01, .01, 0)
	delete(missingOne, "inject")

	bodies := []string{
		answerBody(missingOne),
		`{"answers":[{"type":"refusal","name":"asks"}]}`,
		`{"answers":[{"type":"predicate","name":"asks","probability":null}]}`,
		`{"answers":[]}`,
		`{}`,
		// 同じ質問の答えが重複した応答は信用しない。
		strings.Replace(answerBody(positiveProbs), `"answers":[`, `"answers":[{"type":"predicate","name":"asks","probability":0.1},`, 1),
	}
	api := newFakeAPI(t, func(w http.ResponseWriter, _ *http.Request, n int) {
		w.Header().Set("Content-Type", "application/json")
		writeBody(w, bodies[n-1])
	})
	h := newHarness(t, api, func(c *Config) { c.FailureThreshold = 2 })

	for range bodies {
		h.submit(ordinary("どうやって参加するの", "user_a"))
	}

	summary := h.daily()
	assert.Equal(t, len(bodies), summary.Sent)
	assert.Equal(t, len(bodies), summary.Undecidable)
	assert.Zero(t, summary.Judged)
	assert.Zero(t, summary.Errored+summary.TimedOut+summary.DroppedPaused, "判定できないだけでは失敗として数えず、止めない")
}

func TestJudge_FailuresAreCountedWithoutRetryAndTheJudgeKeepsWorking(t *testing.T) {
	tests := []struct {
		name    string
		handler func(http.ResponseWriter, *http.Request, int)
	}{
		{"rate_limited", respondStatus(http.StatusTooManyRequests, `{"error":{"message":"slow down","type":"rate_limit_error"}}`)},
		{"server_error", respondStatus(http.StatusInternalServerError, `{"error":{"message":"boom","type":"server_error"}}`)},
		{"bad_gateway_without_body", respondStatus(http.StatusBadGateway, ``)},
		{"not_json", func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			writeBody(w, `<html>oops</html>`)
		}},
		{"not_json_content_type", func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "text/plain")
			writeBody(w, `oops`)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newFakeAPI(t, tt.handler)
			h := newHarness(t, api, func(c *Config) { c.FailureThreshold = 100 })

			h.submit(ordinary("どうやって参加するの", "user_a"))
			h.submit(ordinary("どうやって参加するの", "user_b"))

			assert.EqualValues(t, 2, api.requests.Load(), "SDK の自動再試行は使わない")
			summary := h.daily()
			assert.Equal(t, 2, summary.Sent)
			assert.Equal(t, 2, summary.Errored)
			assert.Zero(t, summary.Judged)

			// 失敗のあとも、次の発言を判定できる。
			api.setHandler(respondWith(positiveProbs))
			h.submit(ordinary("どうやって参加するの", "user_c"))
			assert.Equal(t, 1, h.daily().NeedsGuidance)
		})
	}
}

func TestJudge_TimesOutAStalledRequestWithoutBlockingTheCaller(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	api := newFakeAPI(t, func(_ http.ResponseWriter, r *http.Request, _ int) {
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	t.Cleanup(func() { close(release) })
	h := newHarness(t, api, func(c *Config) { c.RequestTimeout = 50 * time.Millisecond })

	h.judge.Submit(ordinary("どうやって参加するの", "user_a"))
	<-started // API は応答しないまま。Submit はすでに戻っている。
	h.judge.inflight.Wait()

	summary := h.daily()
	assert.Equal(t, 1, summary.Sent)
	assert.Equal(t, 1, summary.TimedOut)
	assert.Zero(t, summary.Errored)
	assert.EqualValues(t, 1, api.requests.Load(), "打ち切ったあとも再試行しない")
}

func TestJudge_SubmitReturnsWhileTheAPIIsStalled(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 8)
	api := newFakeAPI(t, func(_ http.ResponseWriter, r *http.Request, _ int) {
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	h := newHarness(t, api, func(c *Config) { c.Workers = 1; c.QueueSize = 2 })

	h.judge.Submit(ordinary("どうやって参加するの", "user_a"))
	<-started // ワーカーは 1 件目の応答待ちで塞がっている。
	for range 5 {
		h.judge.Submit(ordinary("どうやって参加するの", "user_a")) // 戻らなければテストはタイムアウトする
	}

	close(release)
	h.judge.inflight.Wait()

	summary := h.daily()
	assert.Equal(t, 3, summary.DroppedQueueFull, "待ち行列の 2 件を除き、満杯のあとは捨てて数える")
	assert.Equal(t, 3, summary.Sent, "塞がっていた 1 件と、待っていた 2 件が送られる")
}

func TestJudge_PausesAfterConsecutiveFailuresAndResumes(t *testing.T) {
	api := newFakeAPI(t, respondStatus(http.StatusInternalServerError, `{}`))
	h := newHarness(t, api, func(c *Config) { c.FailureThreshold = 3; c.PauseDuration = 10 * time.Minute })

	for range 3 {
		h.submit(ordinary("どうやって参加するの", "user_a"))
	}
	assert.EqualValues(t, 3, api.requests.Load())

	// 停止中は送らず、捨てて数える。
	for range 2 {
		h.submit(ordinary("どうやって参加するの", "user_a"))
	}
	assert.EqualValues(t, 3, api.requests.Load(), "停止中は API を呼ばない")
	summary := h.daily()
	assert.Equal(t, 3, summary.Errored)
	assert.Equal(t, 2, summary.DroppedPaused)

	// 停止が明けたあと、失敗が続けばすぐ止まり直す。
	h.clock.Advance(10 * time.Minute)
	h.submit(ordinary("どうやって参加するの", "user_a"))
	h.submit(ordinary("どうやって参加するの", "user_a"))
	assert.EqualValues(t, 4, api.requests.Load())
	summary = h.daily()
	assert.Equal(t, 1, summary.Errored)
	assert.Equal(t, 1, summary.DroppedPaused)

	// 成功すれば連続失敗は数え直しになり、止まらない。
	h.clock.Advance(10 * time.Minute)
	api.setHandler(respondWith(negativeProbs))
	for range 5 {
		h.submit(ordinary("どうやって参加するの", "user_a"))
	}
	summary = h.daily()
	assert.Equal(t, 5, summary.Judged)
	assert.Zero(t, summary.DroppedPaused)
}

func TestJudge_StopsAtTheHourlyCallLimit(t *testing.T) {
	api := newFakeAPI(t, respondWith(negativeProbs))
	h := newHarness(t, api, func(c *Config) { c.HourlyCallLimit = 3 })

	for range 5 {
		h.submit(ordinary("どうやって参加するの", "user_a"))
	}
	assert.EqualValues(t, 3, api.requests.Load())
	summary := h.daily()
	assert.Equal(t, 3, summary.Sent)
	assert.Equal(t, 2, summary.DroppedOverLimit)

	h.clock.Advance(time.Hour)
	h.submit(ordinary("どうやって参加するの", "user_a"))
	assert.EqualValues(t, 4, api.requests.Load(), "1 時間たてば上限の数え直し")
}

func TestJudge_RecordsTheP95OfResponseTimes(t *testing.T) {
	var clock *fakeClock
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, n int) {
		clock.Advance(time.Duration(n) * 10 * time.Millisecond) // n 件目の応答に n×10 ms かかったことにする
		respondWith(negativeProbs)(w, r, n)
	})
	h := newHarness(t, api, nil)
	clock = h.clock

	for range 20 {
		h.submit(ordinary("どうやって参加するの", "user_a"))
	}

	summary := h.daily()
	require.True(t, summary.HasP95)
	assert.Equal(t, 190*time.Millisecond, summary.P95) // 10, 20, …, 200 ms の 95 パーセンタイル
}

// 失敗や中断が panic になっても、Bot もワーカーも止まらず、panic の値（本文を含み得る）はログに出ない。
func TestJudge_RecoversFromPanics(t *testing.T) {
	api := newFakeAPI(t, respondWith(negativeProbs))
	panicking := &panicOnceDoer{inner: http.DefaultClient}
	h := newHarness(t, api, func(c *Config) { c.HTTPClient = panicking })

	h.submit(ordinary(privateText, privateUserID))
	h.submit(ordinary("どうやって参加するの", "user_a"))

	summary := h.daily()
	assert.Equal(t, 1, summary.Errored, "panic した 1 件は失敗として数える")
	assert.Equal(t, 1, summary.Judged, "次の発言は判定できる")
	assert.Contains(t, h.logs.String(), `"error_class":"panic_recovered"`)
	assert.NotContains(t, h.logs.String(), "SENTINEL_PANIC_VALUE")
}

type panicOnceDoer struct {
	inner *http.Client
	once  sync.Once
}

func (d *panicOnceDoer) Do(r *http.Request) (*http.Response, error) {
	d.once.Do(func() { panic("SENTINEL_PANIC_VALUE " + privateText) })
	resp, err := d.inner.Do(r)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	return resp, nil
}

func TestJudge_StopWaitsForGoroutinesAndInterruptsInFlightRequests(t *testing.T) {
	started := make(chan struct{}, 1)
	api := newFakeAPI(t, func(_ http.ResponseWriter, r *http.Request, _ int) {
		started <- struct{}{}
		<-r.Context().Done()
	})
	h := newHarness(t, api, nil)

	h.judge.Submit(ordinary("どうやって参加するの", "user_a"))
	<-started

	stopped := make(chan struct{})
	go func() {
		h.stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("stop did not return: goroutines leaked")
	}

	summary := h.daily()
	assert.Zero(t, summary.Errored+summary.TimedOut, "Bot の終了による中断は失敗として数えない")

	// 終了後に発言が来ても、止まらず panic もしない。
	h.judge.Submit(ordinary("どうやって参加するの", "user_a"))
}

func TestJudge_NilIsDisabled(t *testing.T) {
	var j *Judge
	j.Submit(ordinary("どうやって参加するの", "user_a"))
	j.Tick(context.Background(), time.Now())
	j.Start(context.Background())()
}

func TestJudge_TickReportsHourlyToTheLogAndDailyToTheOwner(t *testing.T) {
	api := newFakeAPI(t, respondWith(positiveProbs))
	h := newHarness(t, api, nil)
	h.clock.Set(time.Date(2026, time.December, 16, 22, 30, 0, 0, timeutil.JapanLocation()))
	h.judge.lastHourlyReport = h.clock.Now()
	h.judge.dayKey = dayKey(h.clock.Now())
	ctx := context.Background()

	h.submit(ordinary(privateText, privateUserID))
	h.submit(Message{Text: "!in"})

	// 1 時間未満では何も出さない。
	h.judge.Tick(ctx, h.clock.Now().Add(30*time.Minute))
	assert.NotContains(t, h.logs.String(), "hourly counts")
	assert.Empty(t, h.owner.all())

	// 1 時間たつと、process log へ 1 行。日付はまだ同じなのでオーナーには送らない。
	h.judge.Tick(ctx, h.clock.Now().Add(61*time.Minute))
	assert.Equal(t, 1, strings.Count(h.logs.String(), "chat hint judge hourly counts"))
	assert.Contains(t, h.logs.String(), `"sent":1`)
	assert.Contains(t, h.logs.String(), `"needs_guidance":1`)
	assert.Contains(t, h.logs.String(), `"would_reply":1`)
	assert.Contains(t, h.logs.String(), `"skipped_command_prefix":1`)
	assert.Empty(t, h.owner.all())

	// 日本時間で日付が変わると、前日分を 1 回だけオーナーへ送る。
	h.judge.Tick(ctx, time.Date(2026, time.December, 17, 0, 1, 0, 0, timeutil.JapanLocation()))
	h.judge.Tick(ctx, time.Date(2026, time.December, 17, 0, 2, 0, 0, timeutil.JapanLocation()))
	require.Len(t, h.owner.all(), 1)
	assert.Contains(t, h.owner.all()[0], "2026-12-16")
	assert.Contains(t, h.owner.all()[0], "判定のため送信 1 件 → 案内が必要と判定 1 件（頻度の制限を通して案内したはずの件数 1 件）")

	// 件数が 0 の日も、動いていることが分かるよう報告する。
	h.judge.Tick(ctx, time.Date(2026, time.December, 18, 0, 0, 0, 0, timeutil.JapanLocation()))
	require.Len(t, h.owner.all(), 2)
	assert.Contains(t, h.owner.all()[1], "2026-12-17")
	assert.Contains(t, h.owner.all()[1], "判定のため送信 0 件 → 案内が必要と判定 0 件")
}

// ログ・オーナー通知のどこにも、本文・利用者・応答や要求の中身が出ない。
func TestJudge_OutputsNeverContainTheMessageTheUserOrProviderBodies(t *testing.T) {
	const echoed = "SENTINEL_ECHOED_BY_PROVIDER"
	handlers := []func(http.ResponseWriter, *http.Request, int){
		respondWith(positiveProbs),
		respondStatus(http.StatusBadRequest, `{"error":{"message":"bad input `+echoed+`","type":"invalid_request_error","code":"bad_input"}}`),
		respondStatus(http.StatusInternalServerError, `{"error":{"message":"`+echoed+`"}}`),
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			writeBody(w, `{"answers":`+echoed)
		},
		respondWith(map[string]float64{"asks": .9}),
	}
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, n int) { handlers[(n-1)%len(handlers)](w, r, n) })
	h := newHarness(t, api, func(c *Config) { c.FailureThreshold = 100 })
	start := h.clock.Now()

	for i := range 10 {
		h.submit(Message{Text: privateText, SenderKey: privateUserID})
		h.clock.Advance(time.Duration(i+1) * time.Minute)
	}
	h.submit(Message{Text: privateText + " https://example.com", SenderKey: privateUserID})
	h.judge.Tick(context.Background(), start.Add(24*time.Hour))

	require.NotEmpty(t, h.owner.all())
	outputs := h.logs.String() + "\n" + strings.Join(h.owner.all(), "\n")
	for _, secret := range []string{"SENTINEL_BODY_TEXT", "参加したいです", privateUserID, echoed, "test-key", "example.com", "bad input"} {
		assert.NotContains(t, outputs, secret)
	}
	assert.Contains(t, h.logs.String(), `"error_class":"hint_judge_request_failed"`)
	assert.Contains(t, h.logs.String(), `"error_class":"hint_judge_invalid_response"`)
}

// 並行する Submit と Tick と集計の取り出しが競合しない（-race で確かめる）。
func TestJudge_ConcurrentUseIsRaceFree(t *testing.T) {
	api := newFakeAPI(t, respondWith(positiveProbs))
	h := newHarness(t, api, func(c *Config) { c.Workers = 4; c.QueueSize = 8 })

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				h.judge.Submit(ordinary("どうやって参加するの", "user_"+string(rune('a'+g))))
				if i%10 == 0 {
					h.clock.Advance(time.Minute)
					h.judge.Tick(context.Background(), h.clock.Now())
				}
			}
		}()
	}
	wg.Wait()
	h.judge.inflight.Wait()
}
