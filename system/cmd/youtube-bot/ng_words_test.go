package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
	"google.golang.org/api/youtube/v3"

	"app.modules/core/wordsreader"
	"app.modules/core/workspaceapp"
)

// ngWordSecret は、偽のシートの NG ワードすべてに含まれる文字。通知とログに出てはいけない。
const ngWordSecret = "HIMITSU"

// fakeSheets は、メモリ上の偽の Sheets API（http.RoundTripper）。
type fakeSheets struct {
	mu            sync.Mutex
	block, notify [][]any
	fail          bool
	hang          bool
}

func (f *fakeSheets) set(change func(f *fakeSheets)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fakeSheets) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	block, notify, fail, hang := f.block, f.notify, f.fail, f.hang
	f.mu.Unlock()
	if hang {
		<-r.Context().Done()
		return nil, fmt.Errorf("synthetic hang: %w", r.Context().Err())
	}
	if fail {
		return nil, errors.New("synthetic network failure")
	}
	var body any = map[string]any{"sheets": []any{
		map[string]any{"properties": map[string]any{"title": "01_block"}},
		map[string]any{"properties": map[string]any{"title": "02_notify"}},
	}}
	if strings.HasSuffix(r.URL.Path, "/values:batchGet") {
		body = map[string]any{"valueRanges": []any{map[string]any{"values": block}, map[string]any{"values": notify}}}
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode fake response: %w", err)
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(encoded)),
		Request:    r,
	}, nil
}

// wordRows は、n 行の正しい行を作る。最初の行だけ、チャンネル名にも適用する。
func wordRows(name string, n int) [][]any {
	rows := make([][]any, n)
	for i := range rows {
		rows[i] = []any{"TRUE", fmt.Sprintf("%s-%s-%d", ngWordSecret, name, i), map[bool]string{true: "TRUE", false: "FALSE"}[i == 0]}
	}
	return rows
}

func brokenRow() []any { return []any{"TRUE", ngWordSecret + "(", "FALSE"} }

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer // slog の handler が書き込みを直列にする
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}

// ngWordHarness は、偽のシートを読む ngWords を、起動時の読み取りまで済ませたもの。
type ngWordHarness struct {
	t      *testing.T
	sheets *fakeSheets
	owner  *fakeChatApp
	words  *ngWords
}

func newNGWordHarness(t *testing.T, sheets *fakeSheets) *ngWordHarness {
	t.Helper()
	reader, err := wordsreader.NewSpreadsheetReader(t.Context(), "sheet-id", "01", "02", option.WithHTTPClient(&http.Client{Transport: sheets}))
	require.NoError(t, err)
	h := &ngWordHarness{t: t, sheets: sheets, owner: &fakeChatApp{}}
	h.words = &ngWords{read: reader.Read, owner: h.owner}
	require.NoError(t, h.words.load(t.Context()))
	h.words.notifyStartupProblems(t.Context())
	return h
}

// reload は、シートを変えてから1回読み直し、その間に届いた通知を返す。
func (h *ngWordHarness) reload(change func(f *fakeSheets)) []string {
	h.t.Helper()
	h.owner.owner, h.owner.ownerWithErr = nil, nil
	if change != nil {
		h.sheets.set(change)
	}
	h.words.reload(h.t.Context())
	return h.notices()
}

func (h *ngWordHarness) notices() []string {
	h.t.Helper()
	notices := append(append([]string{}, h.owner.owner...), h.owner.ownerWithErr...)
	assert.NotContains(h.t, strings.Join(notices, "\n"), ngWordSecret, "通知に NG ワードを載せない")
	return notices
}

func (h *ngWordHarness) count() int { return h.words.current().Count() }

func TestNGWordsAppliesValidChange(t *testing.T) {
	logs := captureLogs(t)
	h := newNGWordHarness(t, &fakeSheets{block: wordRows("block", 4), notify: wordRows("notify", 2)})
	assert.Empty(t, h.notices(), "正しいシートでの起動では、何も知らせない")
	before := h.words.current()

	assert.Empty(t, h.reload(nil), "変更がなければ知らせない")

	notices := h.reload(func(f *fakeSheets) { f.block = wordRows("block", 5) })
	assert.Equal(t, []string{"NG ワードを更新しました。\n" +
		"ブロック: 4件→5件（うちチャンネル名にも適用: 1件→1件）\n" +
		"通知: 2件→2件（うちチャンネル名にも適用: 1件→1件）"}, notices)
	assert.Equal(t, 5+1+2+1, h.count())
	assert.Equal(t, 4+1+2+1, before.Count(), "取り出し済みの設定は変わらない")

	// 件数が同じでも、語の書き換えは反映する。
	assert.Len(t, h.reload(func(f *fakeSheets) { f.notify = wordRows("other", 2) }), 1)
	assert.Empty(t, h.reload(nil))
	assert.NotContains(t, logs.String(), ngWordSecret, "ログに NG ワードを載せない")
}

func TestNGWordsKeepsPreviousConfigWhileRowsAreBroken(t *testing.T) {
	logs := captureLogs(t)
	h := newNGWordHarness(t, &fakeSheets{block: wordRows("block", 4), notify: wordRows("notify", 2)})
	before := h.words.current()

	// 正しい行の追加と壊れた行が混ざっていても、一部だけを反映しない。
	notices := h.reload(func(f *fakeSheets) { f.block = append(wordRows("block", 5), brokenRow()) })
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "シート「01」の7行目: B列の正規表現が壊れています")
	assert.Contains(t, notices[0], "前の設定を使い続けます")
	assert.Equal(t, before, h.words.current())

	assert.Empty(t, h.reload(nil), "同じ壊れ方は、1回だけ知らせる")
	// 途中で一時的に読めなくても、同じ壊れ方を知らせ直さない。
	for range 3 {
		h.reload(func(f *fakeSheets) { f.fail = true })
	}
	assert.Equal(t, []string{"NG ワードのシートを再び読めるようになりました。"}, h.reload(func(f *fakeSheets) { f.fail = false }))

	// 別の行も壊れたら、知らせる。
	notices = h.reload(func(f *fakeSheets) { f.notify = append(f.notify, []any{"TRUE", ngWordSecret}) })
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "シート「01」の7行目")
	assert.Contains(t, notices[0], "シート「02」の4行目: C列")
	assert.Equal(t, before, h.words.current())

	// 直ったら、まとめて反映して1回だけ知らせる。
	notices = h.reload(func(f *fakeSheets) { f.block, f.notify = wordRows("block", 6), wordRows("notify", 2) })
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "問題が直ったため、更新しました。\nブロック: 4件→6件")
	assert.Empty(t, h.reload(nil))

	// 直したあとで同じ行がまた壊れたら、新しい問題として知らせる。元どおりに戻したときも1回知らせる。
	assert.Len(t, h.reload(func(f *fakeSheets) { f.block = append(f.block, brokenRow()) }), 1)
	assert.Equal(t, []string{"NG ワードのシートの問題が直りました。使用中の設定からの変更はありません。"},
		h.reload(func(f *fakeSheets) { f.block = wordRows("block", 6) }))
	assert.NotContains(t, logs.String(), ngWordSecret, "ログに NG ワードを載せない")
}

func TestNGWordsKeepsPreviousConfigWhileUnreadable(t *testing.T) {
	h := newNGWordHarness(t, &fakeSheets{block: wordRows("block", 4), notify: wordRows("notify", 2)})
	before := h.words.current()
	fail := func(f *fakeSheets) { f.fail = true }

	assert.Empty(t, h.reload(fail), "1回だけの失敗は知らせない")
	notices := h.reload(fail)
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "NG ワードのシートを2回続けて読めませんでした。前の設定を使い続けます")
	assert.Empty(t, h.reload(fail), "続いている間は繰り返さない")
	assert.Equal(t, before, h.words.current())

	assert.Len(t, h.reload(func(f *fakeSheets) { f.fail = false }), 1)
	assert.Empty(t, h.reload(fail), "直ったあとは、また1回目から数える")
	assert.Empty(t, h.reload(func(f *fakeSheets) { f.fail = false }))
}

func TestNGWordsHoldsSharpDecrease(t *testing.T) {
	channelRows := func(n, applied int) [][]any {
		rows := wordRows("block", n)
		for i := range rows {
			rows[i][2] = map[bool]string{true: "TRUE", false: "FALSE"}[i < applied]
		}
		return rows
	}
	tests := map[string]struct {
		change   func(f *fakeSheets)
		wantHold bool
	}{
		"ブロックが0件":        {func(f *fakeSheets) { f.block = nil }, true},
		"通知が0件":          {func(f *fakeSheets) { f.notify = nil }, true},
		"両方が0件":          {func(f *fakeSheets) { f.block, f.notify = nil, nil }, true},
		"全部の行を無効にした":     {func(f *fakeSheets) { f.notify = [][]any{{"FALSE", ngWordSecret, "FALSE"}} }, true},
		"半分より少ない":        {func(f *fakeSheets) { f.block = channelRows(4, 4) }, true},
		"チャンネル名への適用が減った": {func(f *fakeSheets) { f.block = channelRows(10, 1) }, true},
		"ちょうど半分":         {func(f *fakeSheets) { f.block = channelRows(5, 4) }, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			h := newNGWordHarness(t, &fakeSheets{block: channelRows(10, 4), notify: wordRows("notify", 2)})
			before := h.words.current()

			notices := h.reload(tt.change)

			require.Len(t, notices, 1)
			if !tt.wantHold {
				assert.Contains(t, notices[0], "NG ワードを更新しました")
				assert.NotEqual(t, before, h.words.current())
				return
			}
			assert.Contains(t, notices[0], "件数が急に減ったため、変更を反映していません")
			assert.Equal(t, before, h.words.current())
			assert.Empty(t, h.reload(nil), "続いている間は繰り返さない")

			notices = h.reload(func(f *fakeSheets) { f.block, f.notify = channelRows(10, 4), wordRows("notify", 2) })
			assert.Equal(t, []string{"NG ワードのシートの問題が直りました。使用中の設定からの変更はありません。"}, notices)
		})
	}
}

// 起動時に使えない行があれば、使える行だけで起動して1回知らせ、直ったら反映する。
func TestNGWordsStartsWithUsableRows(t *testing.T) {
	h := newNGWordHarness(t, &fakeSheets{block: append([][]any{brokenRow()}, wordRows("block", 4)...), notify: wordRows("notify", 2)})

	notices := h.notices()
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "使える行だけで起動しました")
	assert.Contains(t, notices[0], "シート「01」の2行目: B列の正規表現が壊れています")
	assert.Equal(t, 4+1+2+1, h.count())

	assert.Empty(t, h.reload(nil), "起動時に知らせた問題は、読み直しで繰り返さない")
	notices = h.reload(func(f *fakeSheets) { f.block = wordRows("block", 5) })
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "ブロック: 4件→5件")
}

func TestNGWordsWarnsWhenStartingWithNoWords(t *testing.T) {
	h := newNGWordHarness(t, &fakeSheets{notify: wordRows("notify", 2)})
	assert.Equal(t, []string{"使えるブロックの NG ワードが0件のまま起動しました。シートを確かめてください。"}, h.notices())
	assert.Len(t, h.reload(func(f *fakeSheets) { f.block = wordRows("block", 3) }), 1)
	assert.Equal(t, 3+1+2+1, h.count())
}

// 問題が多くても、通知は Discord の1通の上限（2000字）に収める。
func TestNGWordsLimitsListedProblems(t *testing.T) {
	var rows [][]any
	for range 100 {
		rows = append(rows, []any{"TRUE", ngWordSecret + "|", "FALSE"})
	}
	h := newNGWordHarness(t, &fakeSheets{block: append(rows, wordRows("block", 1)...), notify: wordRows("notify", 1)})
	notices := h.notices()
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "ほか80件")
	assert.Less(t, len([]rune(notices[0])), 2000)
}

// 停止の合図を受けたら、待ち時間でも読み取りの途中でもすぐ戻り、反映も通知もしない。
func TestNGWordsWatchStopsImmediately(t *testing.T) {
	for name, stopAfter := range map[string]time.Duration{
		"待ち時間の途中": ngWordReloadInterval - time.Second,
		"読み取りの途中": ngWordReloadInterval + time.Second,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newNGWordHarness(t, &fakeSheets{block: wordRows("block", 4), notify: wordRows("notify", 2)})
				before := h.words.current()
				h.sheets.set(func(f *fakeSheets) { f.hang = true; f.block = wordRows("block", 5) })
				stopCtx, stop := context.WithCancel(t.Context())
				defer stop()
				time.AfterFunc(stopAfter, stop)
				start := time.Now()

				h.words.watch(stopCtx)

				assert.Equal(t, stopAfter, time.Since(start))
				assert.Equal(t, before, h.words.current())
				assert.Empty(t, h.notices())
			})
		})
	}
}

// ngWordSpy は、発言ごとに渡された設定を記録する chatApp。
type ngWordSpy struct {
	fakeChatApp
	counts map[string]int
}

func (a *ngWordSpy) ProcessMessage(ctx context.Context, config workspaceapp.NGWordConfig, message, userID, name, image string, moderator, owner, member bool) error {
	err := a.fakeChatApp.ProcessMessage(ctx, config, message, userID, name, image, moderator, owner, member)
	a.counts[message] = config.Count()
	return err
}

// シートの読み取りが止まっていてもチャットの処理は進み、設定は1ページの途中では変わらず、次のページから変わる。
func TestNGWordsSwitchAtPageBoundaryWithoutBlockingChat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newNGWordHarness(t, &fakeSheets{block: wordRows("block", 4), notify: wordRows("notify", 2)})
		oldCount := h.count()
		h.sheets.set(func(f *fakeSheets) { f.block = wordRows("block", 5) })
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()

		app := &ngWordSpy{counts: map[string]int{}}
		app.list = func() ([]*youtube.LiveChatMessage, error) {
			if app.lists == 2 {
				stop()
				return textMessages("次のページ"), nil
			}
			return textMessages("読み直しの前", "読み直しの後"), nil
		}
		app.process = func(message string) {
			if message == "読み直しの前" {
				time.Sleep(ngWordReloadInterval + time.Second) // この間に読み直しが終わる
				assert.Equal(t, oldCount+1, h.count())
			}
		}
		var background sync.WaitGroup
		background.Go(func() { h.words.watch(stopCtx) })
		loop := newTestLoop(app)
		loop.ngWordConfig = h.words.current
		loop.run(context.WithoutCancel(stopCtx), stopCtx)
		background.Wait()

		assert.Equal(t, map[string]int{"読み直しの前": oldCount, "読み直しの後": oldCount, "次のページ": oldCount + 1}, app.counts)
	})

	synctest.Test(t, func(t *testing.T) {
		h := newNGWordHarness(t, &fakeSheets{block: wordRows("block", 4), notify: wordRows("notify", 2)})
		h.sheets.set(func(f *fakeSheets) { f.hang = true })
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()
		app := &fakeChatApp{}
		running := ngWordReloadInterval + ngWordReadTimeout
		time.AfterFunc(running-time.Second, stop)
		var background sync.WaitGroup
		background.Go(func() { h.words.watch(stopCtx) })
		loop := newTestLoop(app)
		loop.ngWordConfig = h.words.current
		loop.run(context.WithoutCancel(stopCtx), stopCtx)
		background.Wait()

		assert.Equal(t, int(running/loop.minPollingInterval), app.lists, "取得の間隔は、読み取りの待ちに影響されない")
	})
}

// 読み直しと、チャットの処理からの読み取りが重なっても、データ競合にならない（-race で確かめる）。
func TestNGWordsConcurrentReload(t *testing.T) {
	h := newNGWordHarness(t, &fakeSheets{block: wordRows("block", 4), notify: wordRows("notify", 2)})
	done := make(chan struct{})
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
					assert.Contains(t, []int{8, 9}, h.count(), "新旧が混ざらない")
				}
			}
		})
	}
	for i := range 50 {
		h.reload(func(f *fakeSheets) { f.block = wordRows("block", 4+i%2) })
	}
	close(done)
	readers.Wait()
}

// 読み取りが期限の後に成功を返しても採用しない。起動は失敗し、読み直しでは前の設定を使い続ける。
func TestNGWordsIgnoresWordsArrivingAfterTheDeadline(t *testing.T) {
	late := func(ctx context.Context) (wordsreader.Words, error) {
		<-ctx.Done()
		time.Sleep(time.Second) // 期限の後に、成功として戻る読み取り
		return wordsreader.Words{Block: wordsreader.List{Chat: []string{"late"}, Channel: []string{"late"}}}, nil
	}
	t.Run("起動", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			words := &ngWords{read: late, owner: &fakeChatApp{}}
			require.ErrorIs(t, words.load(t.Context()), context.DeadlineExceeded)
		})
	})
	t.Run("読み直し", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			owner := &fakeChatApp{}
			words := &ngWords{read: func(context.Context) (wordsreader.Words, error) {
				return wordsreader.Words{Block: wordsreader.List{Chat: []string{"a", "b"}, Channel: []string{"a", "b"}}}, nil
			}, owner: owner}
			require.NoError(t, words.load(t.Context()))
			before := words.current().Count()

			words.read = late
			words.reload(t.Context())

			assert.Equal(t, before, words.current().Count(), "期限の後に届いた設定は使わない")
			assert.Equal(t, 1, words.failures, "期限切れの読み取りとして数える")
		})
	})
}
