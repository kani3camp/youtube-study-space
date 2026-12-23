package main

import (
	"context"
	"errors"
	"log"
	"log/slog"
	"os"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"google.golang.org/api/youtube/v3"

	"app.modules/core/repository"
	"app.modules/core/workspaceapp"
	"app.modules/core/youtubebot"
)

// fakeChatApp は、外部に接続しない chatApp。設定しない操作は成功する。
type fakeChatApp struct {
	getToken func() error
	list     func() ([]*youtube.LiveChatMessage, error)
	process  func(message string)
	results  chan workspaceapp.EntryTimeResult // nil なら、AI を待つ入室の機能は無効
	enter    func()

	tokenReads, lists   int
	activeMarks         int
	savedPositions      []repository.LiveChatPosition
	processed           []string
	delayed             []string // 遅れて処理する印（workspaceapp.WithDelayedMessage）が付いた ctx で処理した発言
	canceledInProcess   bool
	entered             int   // AI の答えを受けて処理した入室の数
	finishedAfter       []int // 待っている入室を済ませた時点の、処理済みの発言の数
	liveChat            []string
	owner, ownerWithErr []string
}

func (a *fakeChatApp) GetLiveChatPosition(context.Context) (repository.LiveChatPosition, error) {
	a.tokenReads++
	position := repository.LiveChatPosition{LiveChatID: "chat", PageToken: "token"}
	if a.getToken != nil {
		return position, a.getToken()
	}
	return position, nil
}

func (a *fakeChatApp) SaveLiveChatPosition(_ context.Context, position repository.LiveChatPosition) error {
	a.savedPositions = append(a.savedPositions, position)
	return nil
}

func (a *fakeChatApp) MarkBotActive(context.Context) { a.activeMarks++ }

func (a *fakeChatApp) ListLiveChatMessages(_ context.Context, position repository.LiveChatPosition) (youtubebot.LiveChatPage, error) {
	a.lists++
	page := youtubebot.LiveChatPage{Next: repository.LiveChatPosition{LiveChatID: position.LiveChatID, PageToken: "next"}}
	if a.list == nil {
		return page, nil
	}
	var err error
	page.Messages, err = a.list()
	return page, err
}

func (a *fakeChatApp) ProcessMessage(ctx context.Context, _ workspaceapp.NGWordConfig, message, _, _, _ string, _, _, _ bool) error {
	if a.process != nil {
		a.process(message)
	}
	a.canceledInProcess = a.canceledInProcess || ctx.Err() != nil
	if workspaceapp.IsDelayedMessage(ctx) {
		a.delayed = append(a.delayed, message)
	}
	a.processed = append(a.processed, message)
	return nil
}

func (a *fakeChatApp) EntryTimeResults() <-chan workspaceapp.EntryTimeResult { return a.results }

func (a *fakeChatApp) EnterWithTimeResult(ctx context.Context, _ workspaceapp.EntryTimeResult) {
	a.canceledInProcess = a.canceledInProcess || ctx.Err() != nil
	a.entered++
	if a.enter != nil {
		a.enter()
	}
}

func (a *fakeChatApp) FinishWaitingEntries(ctx context.Context) {
	a.canceledInProcess = a.canceledInProcess || ctx.Err() != nil
	a.finishedAfter = append(a.finishedAfter, len(a.processed))
}

func (a *fakeChatApp) MessageToLiveChat(_ context.Context, message string) {
	a.liveChat = append(a.liveChat, message)
}

func (a *fakeChatApp) WelcomeNewMember(context.Context, string, time.Time) {}

func (a *fakeChatApp) MessageToOwner(_ context.Context, message string) {
	a.owner = append(a.owner, message)
}

func (a *fakeChatApp) MessageToOwnerWithError(_ context.Context, message string, _ error) {
	a.ownerWithErr = append(a.ownerWithErr, message)
}

func newTestLoop(app chatApp) *chatLoop {
	return &chatLoop{
		app:                app,
		ngWordConfig:       func() workspaceapp.NGWordConfig { return workspaceapp.NGWordConfig{} },
		checkMaxSeats:      func(context.Context) {},
		maxSeatsInterval:   time.Minute,
		minPollingInterval: 10 * time.Second,
	}
}

// textMessages は、いま投稿された発言を作る。
func textMessages(texts ...string) []*youtube.LiveChatMessage {
	return textMessagesPublishedAt(time.Now(), texts...)
}

func textMessagesPublishedAt(publishedAt time.Time, texts ...string) []*youtube.LiveChatMessage {
	var messages []*youtube.LiveChatMessage
	for _, text := range texts {
		messages = append(messages, &youtube.LiveChatMessage{
			Snippet: &youtube.LiveChatMessageSnippet{
				Type:               youtubebot.TextMessageEvent,
				PublishedAt:        publishedAt.UTC().Format(time.RFC3339Nano),
				TextMessageDetails: &youtube.LiveChatTextMessageDetails{MessageText: text},
			},
			AuthorDetails: &youtube.LiveChatMessageAuthorDetails{ChannelId: "user"},
		})
	}
	return messages
}

// 発言の処理中に停止の合図を受けても、取得済みのページは最後まで処理し、新しい取得もエラー終了の案内もしない。
func TestChatLoopFinishesFetchedPageWhenStoppedWhileProcessing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()
		app := &fakeChatApp{
			list: func() ([]*youtube.LiveChatMessage, error) { return textMessages("1", "2", "3"), nil },
			process: func(message string) {
				if message == "1" {
					stop()
				}
				time.Sleep(time.Second)
			},
		}
		start := time.Now()

		newTestLoop(app).run(context.WithoutCancel(stopCtx), stopCtx)

		assert.Equal(t, []string{"1", "2", "3"}, app.processed)
		assert.Equal(t, []int{3}, app.finishedAfter, "ページの処理のあとに、AI を待つ入室を済ませる")
		assert.False(t, app.canceledInProcess, "処理中の発言の ctx をキャンセルしない")
		assert.Equal(t, []repository.LiveChatPosition{{LiveChatID: "chat", PageToken: "next"}}, app.savedPositions)
		assert.Equal(t, 1, app.lists)
		assert.Equal(t, 3*time.Second, time.Since(start), "処理のあとは次のポーリングを待たない")
		assert.Empty(t, app.liveChat)
		assert.Empty(t, app.owner)
		assert.Empty(t, app.ownerWithErr)
	})
}

// ポーリングや再試行の待ち時間の途中で停止の合図を受けたら、残りを待たずに終わる。
func TestChatLoopStopsImmediatelyWhileWaiting(t *testing.T) {
	errFetch := errors.New("synthetic failure")
	tests := map[string]struct {
		app       *fakeChatApp
		stopAfter time.Duration
	}{
		"ポーリングの待ち":         {&fakeChatApp{}, 5 * time.Second},
		"取得位置の読み取りの再試行の待ち": {&fakeChatApp{getToken: func() error { return errFetch }}, 20*time.Minute + 500*time.Millisecond},
		"チャット取得の再試行の待ち": {&fakeChatApp{list: func() ([]*youtube.LiveChatMessage, error) {
			return nil, errFetch
		}}, 20*time.Minute + 500*time.Millisecond},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stopCtx, stop := context.WithCancel(t.Context())
				defer stop()
				start := time.Now()
				var reads int
				time.AfterFunc(tt.stopAfter, func() {
					synctest.Wait()
					reads = tt.app.tokenReads
					stop()
				})

				newTestLoop(tt.app).run(context.WithoutCancel(stopCtx), stopCtx)

				assert.Equal(t, tt.stopAfter, time.Since(start))
				assert.Equal(t, reads, tt.app.tokenReads, "合図のあとに取得を始めない")
				assert.Len(t, tt.app.finishedAfter, 1, "AI を待つ入室を済ませてから終わる")
				assert.False(t, tt.app.canceledInProcess)
				assert.Empty(t, tt.app.liveChat)
				assert.Empty(t, tt.app.owner)
			})
		})
	}
}

// 待ちの途中で AI の答えが届いたら、その場で入室を済ませる。次の取得や再試行の時刻は変わらない。
func TestChatLoopHandlesEntryTimeResultsWithoutMovingTheDeadline(t *testing.T) {
	errFetch := errors.New("synthetic failure")
	tests := map[string]struct {
		app  *fakeChatApp
		wait time.Duration
	}{
		"ポーリングの待ち":         {&fakeChatApp{}, 10 * time.Second},
		"取得位置の読み取りの再試行の待ち": {&fakeChatApp{getToken: func() error { return errFetch }}, time.Duration(CalculateRetryIntervalSec(RetryIntervalCalculationBase, 1)) * time.Second},
		"チャット取得の再試行の待ち": {&fakeChatApp{list: func() ([]*youtube.LiveChatMessage, error) {
			return nil, errFetch
		}}, time.Duration(CalculateRetryIntervalSec(RetryIntervalCalculationBase, 1)) * time.Second},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stopCtx, stop := context.WithCancel(t.Context())
				defer stop()
				tt.app.results = make(chan workspaceapp.EntryTimeResult, 2)
				tt.app.enter = func() { time.Sleep(tt.wait / 4) } // 入室の処理にも時間がかかる
				time.AfterFunc(tt.wait/4, func() {
					tt.app.results <- workspaceapp.EntryTimeResult{}
					tt.app.results <- workspaceapp.EntryTimeResult{}
				})
				start := time.Now()
				var readAt []time.Duration
				getToken := tt.app.getToken
				tt.app.getToken = func() error {
					readAt = append(readAt, time.Since(start))
					if getToken != nil {
						return getToken()
					}
					return nil
				}
				time.AfterFunc(tt.wait+time.Millisecond, stop)

				newTestLoop(tt.app).run(context.WithoutCancel(stopCtx), stopCtx)

				assert.Equal(t, []time.Duration{0, tt.wait}, readAt, "答えが届いても、次の取得は早くも遅くもならない")
				assert.Equal(t, 2, tt.app.entered, "待ちの途中で入室を済ませる")
			})
		})
	}
}

// 席数の確認や取得位置の読み取りの途中で停止の合図を受けたら、その周回のチャット取得を始めない。
func TestChatLoopDoesNotFetchWhenStoppedBeforeFetch(t *testing.T) {
	stopCtx, stop := context.WithCancel(t.Context())
	app := &fakeChatApp{getToken: func() error { stop(); return nil }}

	newTestLoop(app).run(context.WithoutCancel(stopCtx), stopCtx)

	assert.Zero(t, app.lists)
}

// 停止の合図によらない終了では、これまでどおりチャットとオーナーに知らせる。
func TestChatLoopNotifiesWhenItPanics(t *testing.T) {
	app := &fakeChatApp{list: func() ([]*youtube.LiveChatMessage, error) { panic("synthetic panic") }}

	assert.Panics(t, func() { newTestLoop(app).run(t.Context(), t.Context()) })

	assert.Len(t, app.liveChat, 1)
	assert.Equal(t, []string{"app stopped!!"}, app.owner)
}

// ログの出力が戻らないときも、停止の依頼・2回目の合図・期限は同じように効く。
func TestWatchStopSignals(t *testing.T) {
	type result struct {
		stoppedAt, exitedAt time.Duration // 開始からの時間。起きなければ -1
		code                int
	}
	const deadline = 5*time.Second + drainTimeout
	tests := map[string]struct {
		signals       []time.Duration
		finishAt      time.Duration // 停止の処理が終わる時刻
		outputBlocked bool
		want          result
	}{
		"処理が終われば強制終了しない":       {[]time.Duration{5 * time.Second}, 10 * time.Second, false, result{5 * time.Second, -1, 0}},
		"2回目の合図ですぐ終わる":         {[]time.Duration{5 * time.Second, 7 * time.Second}, time.Hour, false, result{5 * time.Second, 7 * time.Second, exitCodeForcedStop}},
		"処理が固まっても期限で終わる":       {[]time.Duration{5 * time.Second}, time.Hour, false, result{5 * time.Second, deadline, exitCodeDrainTimeout}},
		"合図がなければ何もせずに戻る":       {nil, time.Hour, false, result{-1, -1, 0}},
		"出力が詰まっても停止を依頼する":      {[]time.Duration{5 * time.Second}, 10 * time.Second, true, result{5 * time.Second, -1, 0}},
		"出力が詰まっても2回目の合図ですぐ終わる": {[]time.Duration{5 * time.Second, 7 * time.Second}, time.Hour, true, result{5 * time.Second, 7 * time.Second, exitCodeForcedStop}},
		"出力が詰まっても期限で終わる":       {[]time.Duration{5 * time.Second}, time.Hour, true, result{5 * time.Second, deadline + forcedExitLogWait, exitCodeDrainTimeout}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				if tt.outputBlocked {
					blockLogOutput(t)
				}
				start := time.Now()
				got := result{stoppedAt: -1, exitedAt: -1}
				signals := make(chan os.Signal, 2)
				for _, at := range tt.signals {
					time.AfterFunc(at, func() { signals <- syscall.SIGINT })
				}
				done := make(chan struct{})
				time.AfterFunc(tt.finishAt, func() { close(done) })

				watchStopSignals(done, signals,
					func() { got.stoppedAt = time.Since(start) },
					func(code int) { got.exitedAt, got.code = time.Since(start), code })

				assert.Equal(t, tt.want, got)
			})
		})
	}
}

// 居座り防止の起動の失敗による停止も、OS の停止の合図と同じ期限つきの経路を通る。
// 通知が長引いても期限の開始は遅れず、通知中の OS の合図1回は「2回目の合図」として扱わない。
func TestStopOnSittingFailureUsesDrainDeadline(t *testing.T) {
	type result struct {
		stoppedAt, exitedAt time.Duration // 開始からの時間。起きなければ -1
		code                int
	}
	const deadline = drainTimeout
	tests := map[string]struct {
		osSignals     []time.Duration // 失敗による停止の依頼（0秒）より後の OS の合図
		notifyBlocks  bool            // 通知が戻らない
		finishAt      time.Duration
		failureAt     time.Duration
		want          result
		osSignalFirst bool // OS の合図を、失敗による停止の依頼の前に送る
	}{
		"処理が終われば強制終了しない":             {nil, false, 10 * time.Second, 5 * time.Second, result{5 * time.Second, -1, 0}, false},
		"通知が戻らなくても期限で終わる":            {nil, true, time.Hour, 5 * time.Second, result{5 * time.Second, 5*time.Second + deadline, exitCodeDrainTimeout}, false},
		"通知中の OS の合図1回では強制終了しない":     {[]time.Duration{7 * time.Second}, true, 30 * time.Second, 5 * time.Second, result{5 * time.Second, -1, 0}, false},
		"OS の合図が2回そろえば強制終了する":        {[]time.Duration{7 * time.Second, 8 * time.Second}, true, time.Hour, 5 * time.Second, result{5 * time.Second, 8 * time.Second, exitCodeForcedStop}, false},
		"OS の合図のあとの失敗による依頼は2回目に数えない": {[]time.Duration{}, false, 30 * time.Second, 7 * time.Second, result{5 * time.Second, -1, 0}, true},
		"OS の合図のあとの失敗による依頼でも期限で終わる":  {[]time.Duration{}, false, time.Hour, 7 * time.Second, result{5 * time.Second, 5*time.Second + deadline, exitCodeDrainTimeout}, true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				got := result{stoppedAt: -1, exitedAt: -1}
				signals := make(chan os.Signal, 4)
				release := make(chan struct{})
				defer close(release)
				var (
					orderMu sync.Mutex
					order   []string
				)
				record := func(step string) {
					orderMu.Lock()
					defer orderMu.Unlock()
					order = append(order, step)
				}
				if tt.osSignalFirst {
					time.AfterFunc(5*time.Second, func() { signals <- syscall.SIGTERM })
				}
				time.AfterFunc(tt.failureAt, func() {
					go stopOnSittingFailure(
						func() { record("request"); requestStopByFailure(signals, "居座り防止の起動の失敗") },
						func() {
							record("notify")
							if tt.notifyBlocks {
								<-release
							}
						})
				})
				for _, at := range tt.osSignals {
					time.AfterFunc(at, func() { signals <- syscall.SIGINT })
				}
				done := make(chan struct{})
				time.AfterFunc(tt.finishAt, func() { close(done) })

				watchStopSignals(done, signals,
					func() {
						if got.stoppedAt < 0 {
							got.stoppedAt = time.Since(start)
						}
					},
					func(code int) { got.exitedAt, got.code = time.Since(start), code })

				assert.Equal(t, tt.want, got)
				synctest.Wait()
				orderMu.Lock()
				defer orderMu.Unlock()
				assert.Equal(t, []string{"request", "notify"}, order, "停止の依頼を通知より先にする")
			})
		})
	}
}

// 受け取りが満杯でも、失敗による停止の依頼は呼び出し元を止めない。
func TestRequestStopByFailureDoesNotBlockWhenFull(t *testing.T) {
	signals := make(chan os.Signal, 1)
	signals <- syscall.SIGTERM

	requestStopByFailure(signals, "x")

	assert.Len(t, signals, 1)
}

// blockLogOutput は、テストが終わるまで slog の出力を戻らなくする。
func blockLogOutput(t *testing.T) {
	t.Helper()
	logger, writer, flags := slog.Default(), log.Writer(), log.Flags()
	release := make(chan struct{})
	slog.SetDefault(slog.New(blockedHandler{release: release}))
	t.Cleanup(func() {
		close(release)
		// slog.SetDefault は標準の log の出力先も変えるため、あわせて戻す。
		slog.SetDefault(logger)
		log.SetOutput(writer)
		log.SetFlags(flags)
	})
}

type blockedHandler struct{ release <-chan struct{} }

func (h blockedHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h blockedHandler) Handle(context.Context, slog.Record) error {
	<-h.release
	return nil
}

func (h blockedHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h blockedHandler) WithGroup(string) slog.Handler { return h }

// 注文メニューの一覧は、毎周のチャット取得の前に読み直す（読み直すかどうかの間隔の判断は呼び出し先が行う）。
func TestChatLoopRefreshesMenuCatalogBeforeEachFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()
		var calls []string
		app := &fakeChatApp{list: func() ([]*youtube.LiveChatMessage, error) {
			calls = append(calls, "fetch")
			if len(calls) == 4 {
				stop()
			}
			return nil, nil
		}}
		loop := newTestLoop(app)
		loop.refreshMenuCatalog = func(context.Context) { calls = append(calls, "refresh") }

		loop.run(context.WithoutCancel(stopCtx), stopCtx)

		assert.Equal(t, []string{"refresh", "fetch", "refresh", "fetch"}, calls)
	})
}
