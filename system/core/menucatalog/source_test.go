package menucatalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const validBody = `{"schemaVersion":1,"items":[` +
	`{"number":1,"code":"sample-tea","names":{"ja":"見本の紅茶"},"image":"https://example.com/a/sample-tea.svg","onSale":true},` +
	`{"number":2,"code":"sample-cake","names":{"ja":"見本のケーキ"},"image":"https://example.com/a/sample-cake.svg","onSale":false}]}`

const otherValidBody = `{"schemaVersion":1,"items":[` +
	`{"number":1,"code":"sample-tea","names":{"ja":"見本の紅茶"},"image":"https://example.com/a/sample-tea.svg","onSale":true},` +
	`{"number":2,"code":"sample-cake","names":{"ja":"見本のケーキ"},"image":"https://example.com/a/sample-cake.svg","onSale":true}]}`

// 取得先を差し替えられるテスト用サーバー。応答は handler を入れ替えて変える。
type testServer struct {
	server  *httptest.Server
	handler atomic.Value // http.HandlerFunc
	calls   atomic.Int32
}

func newTestServer(t *testing.T) (*testServer, *Source) {
	t.Helper()
	ts := &testServer{}
	ts.respond(http.StatusOK, validBody)
	ts.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ts.calls.Add(1)
		ts.handler.Load().(http.HandlerFunc)(w, r) //nolint:errcheck // 型アサーションは常に成功する（respond/handler.Store だけが入れる）
	}))
	t.Cleanup(ts.server.Close)
	source := NewSource(ts.server.URL + "/menu.json")
	source.client.Transport = ts.server.Client().Transport
	return ts, source
}

func (ts *testServer) respond(status int, body string) {
	ts.handler.Store(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(body)) //nolint:errcheck // テスト用サーバー。切断後の書き込み失敗は検査対象ではない
	}))
}

var t0 = time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)

func TestSource_LoadsCatalogAndReportsUpdateOnlyWhenContentChanges(t *testing.T) {
	ts, source := newTestServer(t)
	assert.Nil(t, source.Current(), "読むまでは一覧がない")

	first := source.RefreshIfDue(t.Context(), t0)
	require.NoError(t, first.Err)
	assert.True(t, first.Attempted)
	assert.True(t, first.Updated, "最初の一覧は更新として知らせる")
	assert.Equal(t, 1, first.OnSaleCount)
	require.NotNil(t, source.Current())

	same := source.RefreshIfDue(t.Context(), t0.Add(RefreshInterval))
	require.NoError(t, same.Err)
	assert.True(t, same.Attempted)
	assert.False(t, same.Updated, "内容が同じなら更新として知らせない")

	ts.respond(http.StatusOK, otherValidBody)
	changed := source.RefreshIfDue(t.Context(), t0.Add(2*RefreshInterval))
	require.NoError(t, changed.Err)
	assert.True(t, changed.Updated)
	assert.Equal(t, 2, changed.OnSaleCount)
	item, ok := source.Current().Lookup(2)
	require.True(t, ok)
	assert.True(t, item.OnSale, "切り替わった一覧で引く")
}

func TestSource_FetchesOnlyWhenIntervalHasElapsed(t *testing.T) {
	ts, source := newTestServer(t)

	require.True(t, source.RefreshIfDue(t.Context(), t0).Attempted)
	assert.False(t, source.RefreshIfDue(t.Context(), t0.Add(RefreshInterval-time.Second)).Attempted)
	assert.Equal(t, int32(1), ts.calls.Load())

	assert.True(t, source.RefreshIfDue(t.Context(), t0.Add(RefreshInterval)).Attempted)
	assert.Equal(t, int32(2), ts.calls.Load())

	// 時計が戻っても、次の取得を止めたままにしない。
	assert.True(t, source.RefreshIfDue(t.Context(), t0).Attempted)
}

func TestSource_KeepsLastGoodCatalogOnFailure(t *testing.T) {
	broken := map[string]func(ts *testServer){
		"500":         func(ts *testServer) { ts.respond(http.StatusInternalServerError, "") },
		"403":         func(ts *testServer) { ts.respond(http.StatusForbidden, "") },
		"壊れた JSON":    func(ts *testServer) { ts.respond(http.StatusOK, `{"schemaVersion":1,"items":[`) },
		"検査に通らない一覧":   func(ts *testServer) { ts.respond(http.StatusOK, `{"schemaVersion":2,"items":[]}`) },
		"1MiB を超える本文": func(ts *testServer) { ts.respond(http.StatusOK, validBody+strings.Repeat(" ", MaxBodyBytes)) },
		"リダイレクト": func(ts *testServer) {
			ts.handler.Store(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/elsewhere.json", http.StatusFound)
			}))
		},
	}
	for name, breakServer := range broken {
		t.Run(name, func(t *testing.T) {
			ts, source := newTestServer(t)
			require.NoError(t, source.RefreshIfDue(t.Context(), t0).Err)
			before := source.Current()

			breakServer(ts)
			result := source.RefreshIfDue(t.Context(), t0.Add(RefreshInterval))

			require.Error(t, result.Err)
			assert.False(t, result.Updated)
			assert.Same(t, before, source.Current(), "最後に読めた一覧で続ける")
		})
	}
}

func TestSource_FetchIsCutOffByTimeout(t *testing.T) {
	stall := map[string]http.HandlerFunc{
		"応答が来ない": func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
		"本文の途中で止まる": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "1000")
			w.Write([]byte(`{"schemaVersion":`)) //nolint:errcheck // テスト用サーバー。切断後の書き込み失敗は検査対象ではない
			w.(http.Flusher).Flush()             //nolint:errcheck // 型アサーションは常に成功する（httptest のサーバー）
			<-r.Context().Done()
		},
	}
	for name, handler := range stall {
		t.Run(name, func(t *testing.T) {
			ts, source := newTestServer(t)
			ts.handler.Store(handler)
			source.timeout = 50 * time.Millisecond

			start := time.Now()
			result := source.RefreshIfDue(t.Context(), t0)

			require.Error(t, result.Err)
			var fetchErr *FetchError
			require.ErrorAs(t, result.Err, &fetchErr)
			assert.Equal(t, "timeout", fetchErr.Kind)
			assert.Less(t, time.Since(start), 2*time.Second)
			assert.Nil(t, source.Current())
		})
	}
}

func TestFetchTimeoutIsTwoSeconds(t *testing.T) {
	assert.Equal(t, 2*time.Second, NewSource("https://example.com/menu.json").timeout)
}

func TestSource_StartupFailureThenRecovery(t *testing.T) {
	ts, source := newTestServer(t)
	ts.respond(http.StatusServiceUnavailable, "")

	first := source.RefreshIfDue(t.Context(), t0)
	require.Error(t, first.Err)
	assert.Nil(t, source.Current(), "起動時に読めなければ一覧はない")

	ts.respond(http.StatusOK, validBody)
	recovered := source.RefreshIfDue(t.Context(), t0.Add(RefreshInterval))
	require.NoError(t, recovered.Err)
	assert.True(t, recovered.Updated)
	assert.Zero(t, recovered.ConsecutiveFailures)
	require.NotNil(t, source.Current())
}

func TestSource_NotifiesOnlyOnceWhenFailuresReachThreshold(t *testing.T) {
	ts, source := newTestServer(t)
	ts.respond(http.StatusBadGateway, "")

	var notified []int
	for i := range FailureNotifyThreshold + 5 {
		result := source.RefreshIfDue(t.Context(), t0.Add(time.Duration(i)*RefreshInterval))
		require.Error(t, result.Err)
		assert.Equal(t, i+1, result.ConsecutiveFailures)
		if result.NotifyFailure {
			notified = append(notified, result.ConsecutiveFailures)
		}
	}
	assert.Equal(t, []int{FailureNotifyThreshold}, notified, "10回続いたときに1回だけ")

	// 復旧すると数え直し、再び10回続いたら、もう一度だけ知らせる。
	ts.respond(http.StatusOK, validBody)
	now := t0.Add(100 * RefreshInterval)
	require.NoError(t, source.RefreshIfDue(t.Context(), now).Err)
	ts.respond(http.StatusBadGateway, "")
	notified = nil
	for i := range FailureNotifyThreshold {
		now = now.Add(RefreshInterval)
		if source.RefreshIfDue(t.Context(), now).NotifyFailure {
			notified = append(notified, i+1)
		}
	}
	assert.Equal(t, []int{FailureNotifyThreshold}, notified)
}

func TestSource_NonConsecutiveFailuresDoNotNotify(t *testing.T) {
	ts, source := newTestServer(t)
	now := t0
	for range 3 * FailureNotifyThreshold {
		ts.respond(http.StatusBadGateway, "")
		assert.False(t, source.RefreshIfDue(t.Context(), now).NotifyFailure)
		now = now.Add(RefreshInterval)
		ts.respond(http.StatusOK, validBody)
		require.NoError(t, source.RefreshIfDue(t.Context(), now).Err)
		now = now.Add(RefreshInterval)
	}
}

func TestSource_RejectsNonHTTPSURLsWithoutLeakingThem(t *testing.T) {
	for _, raw := range []string{"", "http://example.com/menu.json", "ftp://example.com/menu.json", "https:///menu.json", "://bad"} {
		source := NewSource(raw)
		result := source.RefreshIfDue(t.Context(), t0)
		var fetchErr *FetchError
		require.ErrorAs(t, result.Err, &fetchErr, "url=%q", raw)
		assert.Equal(t, "invalid-url", fetchErr.Kind)
		if raw != "" {
			assert.NotContains(t, result.Err.Error(), "example.com")
		}
		assert.Nil(t, source.Current())
	}
}

func TestFetchErrorDoesNotContainURL(t *testing.T) {
	// 接続できない取得先。net/http のエラーは URL を含むが、FetchError は分類だけを残す。
	source := NewSource("https://unreachable.example.invalid/secret-bucket/menu.json")
	result := source.RefreshIfDue(t.Context(), t0)
	require.Error(t, result.Err)
	assert.NotContains(t, result.Err.Error(), "unreachable")
	assert.NotContains(t, result.Err.Error(), "secret-bucket")
}

func TestSource_CanceledContextIsClassified(t *testing.T) {
	_, source := newTestServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result := source.RefreshIfDue(ctx, t0)
	var fetchErr *FetchError
	require.ErrorAs(t, result.Err, &fetchErr)
	assert.Equal(t, "canceled", fetchErr.Kind)
}
