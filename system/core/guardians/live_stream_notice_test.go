package guardians

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	"google.golang.org/api/youtube/v3"

	"app.modules/core/moderatorbot"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
)

var errSynthetic = errors.New("synthetic failure")

// sentinel は、ログにも通知にも出てはいけない、API の応答の本文。
const sentinel = "response-body-must-not-leak"

// scene は、ある時刻に偽の YouTube API が返す配信の状態。
type scene struct {
	boundStreams []string // 配信中の枠ごとの、対応するストリームの ID
	stream       string   // 存在するストリーム s1 の状態
	health       string
	apiStatus    int // 0 以外のとき、API はこの HTTP ステータスで失敗する
}

var (
	healthy     = scene{boundStreams: []string{"s1"}, stream: "active", health: "good"}
	noBroadcast = scene{stream: "inactive", health: "noData"}
	notFound    = scene{boundStreams: []string{"other"}, stream: "active", health: "good"}
	stopped     = scene{boundStreams: []string{"s1"}, stream: "inactive", health: "noData"}
	unhealthy   = scene{boundStreams: []string{"s1"}, stream: "active", health: "bad"}
	apiDown     = scene{apiStatus: http.StatusServiceUnavailable}
)

// watch は、毎分新しい監視を作って動かす。回をまたいで残るのは Firestore の代わりの state だけ。
type watch struct {
	repository.Repository // 使わない操作を呼んだら panic させる
	moderatorbot.DummyMessageBot

	t   *testing.T
	now time.Time

	scene          scene
	broadcastCalls int
	streamCalls    int
	transportErr   error // 設定したとき、応答の代わりに返すエラー

	botActiveAt time.Time // Bot の最後の記録。ゼロなら、記録を残す版の Bot を動かしたことがない
	botRunning  bool      // true の間は、確認のたびに Bot の記録が新しくなっている

	state            repository.LiveStreamWatchStateDoc
	saves            int
	readErr, saveErr error
	readHangs        bool   // 期限が来るまで、記録の読み取りから戻らない
	afterNextRead    func() // 次の読み取りで記録を読んだ直後に1回だけ呼ぶ（重なって動く別の回を差し込む）

	sendErr        error
	duringNextSend func()        // 次の送信の最中に1回だけ呼ぶ（重なって動く別の回を差し込む）
	sendTimeLeft   time.Duration // 最後の送信のときに、ctx の期限まで残っていた時間
	sent           []string      // 届いた通知（"15:04 本文"）
}

func newWatch(t *testing.T) *watch {
	return &watch{t: t, now: time.Date(2026, 12, 17, 10, 0, 0, 0, timeutil.JapanLocation())}
}

// RoundTrip は偽の YouTube API として、通信せずに w.scene の応答を返す。
func (w *watch) RoundTrip(r *http.Request) (*http.Response, error) {
	if w.transportErr != nil {
		return nil, w.transportErr
	}
	if err := r.Context().Err(); err != nil {
		return nil, fmt.Errorf("fake YouTube API: %w", err)
	}
	rw := httptest.NewRecorder()
	if w.scene.apiStatus != 0 {
		rw.WriteHeader(w.scene.apiStatus)
		_, err := rw.WriteString(`{"error":{"code":503,"message":"` + sentinel + `","errors":[{"reason":"backendError","message":"` + sentinel + `"}]}}`)
		assert.NoError(w.t, err)
	} else {
		var body any
		if strings.HasSuffix(r.URL.Path, "/liveBroadcasts") {
			w.broadcastCalls++
			response := &youtube.LiveBroadcastListResponse{}
			for _, id := range w.scene.boundStreams {
				response.Items = append(response.Items, &youtube.LiveBroadcast{
					Snippet:        &youtube.LiveBroadcastSnippet{},
					ContentDetails: &youtube.LiveBroadcastContentDetails{BoundStreamId: id},
				})
			}
			body = response
		} else {
			w.streamCalls++
			// 「全件のうち先頭の何件か」ではなく、枠に対応するストリームを ID で求める。
			ids := r.URL.Query()["id"]
			assert.Empty(w.t, r.URL.Query().Get("mine"))
			assert.NotEmpty(w.t, ids)
			response := &youtube.LiveStreamListResponse{}
			if slices.Contains(ids, "s1") {
				response.Items = append(response.Items, &youtube.LiveStream{
					Id: "s1",
					Status: &youtube.LiveStreamStatus{
						StreamStatus: w.scene.stream,
						HealthStatus: &youtube.LiveStreamHealthStatus{Status: w.scene.health},
					},
				})
			}
			body = response
		}
		assert.NoError(w.t, json.NewEncoder(rw).Encode(body))
	}
	return rw.Result(), nil
}

func (w *watch) youtubeOptions() []option.ClientOption {
	return []option.ClientOption{option.WithHTTPClient(&http.Client{Transport: w})}
}

func (w *watch) ReadLiveStreamWatchState(ctx context.Context) (repository.LiveStreamWatchStateDoc, error) {
	if w.readHangs {
		<-ctx.Done()
		return repository.LiveStreamWatchStateDoc{}, fmt.Errorf("fake Firestore: %w", ctx.Err())
	}
	if w.readErr != nil {
		return repository.LiveStreamWatchStateDoc{}, w.readErr
	}
	state := w.state
	if during := w.afterNextRead; during != nil {
		w.afterNextRead = nil
		during()
	}
	return state, nil
}

// ReplaceLiveStreamWatchState は Firestore の実装と同じく、記録が expected のままのときだけ置き換える。
func (w *watch) ReplaceLiveStreamWatchState(_ context.Context, expected, next repository.LiveStreamWatchStateDoc) error {
	w.saves++
	if w.saveErr != nil {
		return w.saveErr
	}
	if !w.state.Equal(expected) {
		return repository.ErrLiveStreamWatchStateChanged
	}
	w.state = next
	return nil
}

func (w *watch) SendMessage(ctx context.Context, message string) error {
	if deadline, ok := ctx.Deadline(); ok {
		w.sendTimeLeft = time.Until(deadline)
	}
	if during := w.duringNextSend; during != nil {
		w.duringNextSend = nil
		during()
	}
	if w.sendErr != nil {
		return w.sendErr
	}
	w.sent = append(w.sent, w.now.Format("15:04 ")+message)
	return nil
}

func (w *watch) check() CheckResult {
	if w.botRunning {
		w.botActiveAt = w.now.Add(-10 * time.Second)
	}
	checker := &LiveStreamChecker{
		repository:     w,
		alertOwnerBot:  w,
		credentials:    repository.CredentialsConfigDoc{BotActiveAt: w.botActiveAt},
		youtubeOptions: w.youtubeOptions(),
		now:            func() time.Time { return w.now },
	}
	result := checker.Check(w.t.Context())
	checker.Report(w.t.Context(), result)
	return result
}

// run は s の状態のまま、1分ごとの確認を minutes 回行い、その間に届いた通知を返す。
func (w *watch) run(s scene, minutes int) []string {
	w.scene = s
	before := len(w.sent)
	for range minutes {
		w.check()
		w.now = w.now.Add(time.Minute)
	}
	return w.sent[before:]
}

func TestCheckClassifiesLiveStream(t *testing.T) {
	ready := healthy
	ready.stream, ready.health = "ready", "ok"
	bothBad := scene{boundStreams: []string{"s1"}, stream: "error", health: "bad"}
	oneOfTwoMissing := healthy
	oneOfTwoMissing.boundStreams = []string{"s1", "other"}
	stoppedWinsOverUnhealthy := unhealthy
	stoppedWinsOverUnhealthy.boundStreams = []string{"s1", "other"}

	tests := map[string]struct {
		scene scene
		want  problemKind
	}{
		"正常":               {healthy, problemNone},
		"入力の準備完了":          {ready, problemNone},
		"配信中の枠がない":         {noBroadcast, problemNoBroadcast},
		"対応するストリームがない":     {notFound, problemStreamNotFound},
		"入力の状態が異常":         {stopped, problemInputStopped},
		"状態と品質が両方異常":       {bothBad, problemInputStopped},
		"品質だけ異常":           {unhealthy, problemInputUnhealthy},
		"APIの失敗":           {apiDown, problemCheckFailed},
		"2つの枠の片方だけ対応なし":    {oneOfTwoMissing, problemStreamNotFound},
		"枠にストリームが設定されていない": {scene{boundStreams: []string{""}}, problemStreamNotFound},
		"品質の低下より重い異常を優先する": {stoppedWinsOverUnhealthy, problemStreamNotFound},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			w := newWatch(t)
			w.scene = tt.scene
			assert.Equal(t, tt.want, w.check().problem)
		})
	}
}

func TestCheckKeepsAPIErrorIdentity(t *testing.T) {
	w := newWatch(t)
	w.scene = apiDown
	var apiErr *googleapi.Error
	require.ErrorAs(t, w.check().err, &apiErr)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	checker := &LiveStreamChecker{youtubeOptions: w.youtubeOptions()}
	require.ErrorIs(t, checker.Check(ctx).err, context.Canceled)
}

// 正常なときの API の呼び出しは今までと同じ2回で、記録は書かない。配信中の枠がないときはストリームを取得しない。
func TestCheckAPICallsAndWrites(t *testing.T) {
	w := newWatch(t)
	w.run(healthy, 10)
	assert.Equal(t, 10, w.broadcastCalls)
	assert.Equal(t, 10, w.streamCalls)
	assert.Zero(t, w.saves)

	w.run(noBroadcast, 30)
	assert.Equal(t, 40, w.broadcastCalls)
	assert.Equal(t, 10, w.streamCalls)
	assert.Equal(t, 2, w.saves, "異常の始まりと、初報のあとだけ書く")
}

func TestReportIgnoresShortGaps(t *testing.T) {
	w := newWatch(t)
	for range 3 {
		w.run(healthy, 3)
		w.run(noBroadcast, 3)
		w.run(notFound, 2)
	}
	w.run(healthy, 3)

	assert.Empty(t, w.sent)
	assert.Equal(t, repository.LiveStreamWatchStateDoc{}, w.state)
}

// 止まったまま続くと、初報のあとのまとめは 30分・1時間・2時間…と間隔が延び、最長で1日1回になる。
func TestReportBacksOffDuringLongOutage(t *testing.T) {
	w := newWatch(t)
	sent := w.run(noBroadcast, 5*24*60)

	require.Len(t, sent, 10)
	assert.Equal(t, "10:05 配信監視: 配信中のライブ配信が見つかりません。異常が5分続いています（12/17 10:00から）。続く間は間隔を空けて（次は約30分後）、直ったら1回知らせます。", sent[0])
	assert.Equal(t, "10:35 配信監視: 配信中のライブ配信が見つかりません。異常が35分続いています（12/17 10:00から）。続く場合、次は約1時間後に知らせます。", sent[1])
	var times []string
	for _, message := range sent {
		times = append(times, message[:5])
	}
	// 10:05 → +30分 → +1時間 → +2時間 → +4時間 → +8時間 → +16時間 → +24時間 → …
	assert.Equal(t, []string{"10:05", "10:35", "11:35", "13:35", "17:35", "01:35", "17:35", "17:35", "17:35", "17:35"}, times)
}

func TestReportRecoveryOnce(t *testing.T) {
	w := newWatch(t)
	w.run(noBroadcast, 70)

	assert.Equal(t, []string{
		"11:10 配信監視: 正常に戻りました。異常が続いていた時間は1時間10分です（12/17 10:00から12/17 11:10まで）。",
	}, w.run(healthy, 60))

	sent := w.run(stopped, 10) // 復旧のあとは、新しい異常として初報から知らせる
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0], "12:15 配信監視: 配信の入力に異常があります（ストリームの状態: inactive、品質: noData）。異常が5分続いています")
}

// 状態と品質が同時に悪くても、通知は1通にまとめる。
func TestReportCombinesStatusAndHealth(t *testing.T) {
	w := newWatch(t)
	sent := w.run(scene{boundStreams: []string{"s1"}, stream: "error", health: "bad"}, 30)

	require.Len(t, sent, 1)
	assert.Contains(t, sent[0], "ストリームの状態: error、品質: bad")
}

// まとめの間隔が延びたあとでも、異常の種類が変わったら、最後の通知から30分以上空いていれば知らせる。
func TestReportProblemChange(t *testing.T) {
	w := newWatch(t)
	w.run(unhealthy, 5*60) // 最後のまとめは13:35、次の予定は17:35
	sent := w.run(noBroadcast, 60)

	require.Len(t, sent, 2)
	assert.True(t, strings.HasPrefix(sent[0], "15:00 "), sent[0])
	assert.Contains(t, sent[0], "配信中のライブ配信が見つかりません。異常が5時間0分続いています（12/17 10:00から）。続く場合、次は約30分後")
	assert.True(t, strings.HasPrefix(sent[1], "15:30 "), sent[1])
}

// 異常の種類が毎分入れ替わっても、初報は遅れず、通知は30分に1通までに収まる。
func TestReportAlternatingProblems(t *testing.T) {
	w := newWatch(t)
	for range 60 {
		w.run(unhealthy, 1)
		w.run(stopped, 1)
	}
	require.NotEmpty(t, w.sent)
	assert.True(t, strings.HasPrefix(w.sent[0], "10:05 "), w.sent[0])
	assert.LessOrEqual(t, len(w.sent), 4)
}

func TestReportIgnoresSingleCheckFailures(t *testing.T) {
	w := newWatch(t)
	for range 30 {
		w.run(healthy, 1)
		w.run(apiDown, 1)
	}
	w.run(healthy, 1)
	assert.Empty(t, w.sent)
	assert.Equal(t, repository.LiveStreamWatchStateDoc{}, w.state)

	w.run(noBroadcast, 5*60)
	for range 30 { // 配信の異常を知らせたあとの、延びた間隔も戻さない
		assert.Empty(t, w.run(apiDown, 1))
		assert.Empty(t, w.run(noBroadcast, 1))
	}
}

const apiDownDetail = "最新のエラー: broadcasts.List（error_kind=http error_code=backendError error_status=503 error_type=*apierror.APIError）"

// 確認できない状態が続いたら、監視ができていないことを知らせ、以後は間隔を延ばす。
func TestReportLongCheckFailure(t *testing.T) {
	w := newWatch(t)
	sent := w.run(apiDown, 70)
	assert.Equal(t, []string{
		"10:30 配信監視: 監視ができていません。配信の状態は分かりません。確認の失敗が30分続いています（12/17 10:00から）。続く間は間隔を空けて（次は約30分後）、直ったら1回知らせます。\n" + apiDownDetail,
		"11:00 配信監視: 監視ができていません。配信の状態は分かりません。確認の失敗が1時間0分続いています（12/17 10:00から）。続く場合、次は約1時間後に知らせます。\n" + apiDownDetail,
	}, sent)

	assert.Equal(t, []string{
		"11:10 配信監視: 監視を再開しました。配信は正常です。確認できなかった時間は1時間10分です（12/17 10:00から12/17 11:10まで）。",
	}, w.run(healthy, 60))
}

// 配信の異常のまとめの間隔が延びている間でも、確認の失敗が続けば別に知らせる。
// 再び確認できたら、その結果に応じて、続いている異常か復旧を知らせる。
func TestReportCheckFailureDuringLongOutage(t *testing.T) {
	newOutage := func(t *testing.T) *watch {
		w := newWatch(t)
		w.run(noBroadcast, 2*24*60) // 以後のまとめは1日ごと
		sent := w.run(apiDown, 40)
		require.Len(t, sent, 1)
		assert.Contains(t, sent[0], "10:30 配信監視: 監視ができていません")
		return w
	}
	t.Run("異常が続いていた", func(t *testing.T) {
		sent := newOutage(t).run(noBroadcast, 60)
		require.Len(t, sent, 1)
		assert.Contains(t, sent[0], "監視を再開しました。配信中のライブ配信が見つかりません。")
	})
	t.Run("直っていた", func(t *testing.T) {
		sent := newOutage(t).run(healthy, 60)
		require.Len(t, sent, 2)
		assert.Contains(t, sent[0], "監視を再開しました")
		assert.Contains(t, sent[1], "正常に戻りました。異常が続いていた時間は48時間40分です")
	})
}

// API や OAuth の応答の本文は、ログにも通知にも出さない。
func TestErrorBodiesDoNotLeak(t *testing.T) {
	var logs bytes.Buffer
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(original) })

	w := newWatch(t)
	w.run(apiDown, 40)
	w.transportErr = &oauth2.RetrieveError{ErrorCode: "invalid_grant", ErrorDescription: sentinel, Body: []byte(sentinel), Response: &http.Response{StatusCode: 400}}
	w.run(healthy, 60)

	messages := strings.Join(w.sent, "\n")
	assert.Contains(t, messages, apiDownDetail)
	assert.Contains(t, messages, "broadcasts.List（error_kind=oauth2 error_code=invalid_grant error_status=400 error_type=*oauth2.RetrieveError）")
	assert.Contains(t, logs.String(), `"error_code":"invalid_grant"`)
	assert.NotContains(t, messages+logs.String(), sentinel)
}

// 送信に失敗した通知は、知らせたことにせず、次の回に送り直す。
func TestReportRetriesUndeliveredNotices(t *testing.T) {
	w := newWatch(t)
	w.sendErr = errSynthetic
	w.run(noBroadcast, 10)
	w.sendErr = nil
	sent := w.run(noBroadcast, 10)
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0], "10:10 配信監視: 配信中のライブ配信が見つかりません。異常が10分続いています（12/17 10:00から）")

	w.sendErr = errSynthetic
	w.run(healthy, 3)
	w.sendErr = nil
	sent = w.run(healthy, 10)
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0], "10:23 配信監視: 正常に戻りました")
}

// 記録を保存できないときは、異常の長さが分からないので、見つけるたびに知らせる。正常な間は知らせない。
func TestReportWhenStateCannotBeSaved(t *testing.T) {
	w := newWatch(t)
	w.saveErr = errSynthetic
	assert.Empty(t, w.run(healthy, 5))
	sent := w.run(noBroadcast, 3)
	require.Len(t, sent, 3)
	assert.Equal(t, "10:05 配信監視: 配信中のライブ配信が見つかりません。監視の記録を使えないため、続いた時間を確かめずに知らせています。記録できるまで、確認のたびに届くことがあります。", sent[0])

	w.saveErr = nil
	sent = w.run(noBroadcast, 30) // 保存できるようになったら、通常の間隔に戻る
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0], "異常が5分続いています（12/17 10:08から）")
}

// 記録を読めないときもすぐに知らせる。今の記録が分からないので書き換えず、読めるようになったら記録から続ける。
func TestReportWhenStateCannotBeRead(t *testing.T) {
	w := newWatch(t)
	w.readErr = errSynthetic
	assert.Empty(t, w.run(healthy, 5))
	sent := w.run(noBroadcast, 1)
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0], "配信中のライブ配信が見つかりません。監視の記録を使えないため")
	assert.Zero(t, w.saves, "読めない回は記録を書き換えない")

	w.readErr = nil
	sent = w.run(noBroadcast, 20)
	require.Len(t, sent, 1, "記録に残っていない異常として数え直し、初報を1回送る")
	assert.Contains(t, sent[0], "異常が5分続いています（12/17 10:06から）")
	assert.Len(t, w.run(healthy, 5), 1)
}

// 配信の異常を知らせた後に、記録を読めない回に確認も失敗しても、配信の異常の記録は消えず、直ったら復旧を知らせる。
func TestReportKeepsProblemRecordWhenStateCannotBeReadDuringCheckFailure(t *testing.T) {
	w := newWatch(t)
	sent := w.run(noBroadcast, 6)
	require.Len(t, sent, 1)
	before := w.state

	w.readErr = errSynthetic
	w.run(apiDown, 1)
	assert.Equal(t, before, w.state, "読めない回は記録を書き換えない")

	w.readErr = nil
	sent = w.run(healthy, 1)
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0], "10:07 配信監視: 正常に戻りました。異常が続いていた時間は7分です（12/17 10:00から12/17 10:07まで）。")
	assert.Equal(t, repository.LiveStreamWatchStateDoc{}, w.state)
}

// 毎分の監視が重なって動いても、同じ通知は1回だけ送り、遅れた回が古い記録で上書きしない。
func TestReportDoesNotDuplicateNoticesWhenRunsOverlap(t *testing.T) {
	t.Run("初報", func(t *testing.T) {
		w := newWatch(t)
		assert.Empty(t, w.run(noBroadcast, 5))
		// 10:05 の回が記録を読んだ直後に、重なった別の回が同じ記録を読んで知らせ終える。
		w.afterNextRead = func() { w.check() }
		sent := w.run(noBroadcast, 1)
		require.Len(t, sent, 1)
		assert.Contains(t, sent[0], "10:05 配信監視: 配信中のライブ配信が見つかりません。異常が5分続いています")
		assert.Equal(t, 1, w.state.Problem.Count, "遅れた回は、知らせた記録を上書きしない")

		assert.Empty(t, w.run(noBroadcast, 20), "次のまとめまで、どちらの回からも届かない")
	})
	t.Run("復旧", func(t *testing.T) {
		w := newWatch(t)
		require.Len(t, w.run(noBroadcast, 6), 1)
		w.afterNextRead = func() { w.check() }
		sent := w.run(healthy, 1)
		require.Len(t, sent, 1)
		assert.Contains(t, sent[0], "正常に戻りました")
		assert.Equal(t, repository.LiveStreamWatchStateDoc{}, w.state)
	})
	t.Run("遅れた回が古い結果を持っている", func(t *testing.T) {
		w := newWatch(t)
		require.Len(t, w.run(noBroadcast, 35), 1)
		// 10:35 はまとめの時期。遅れた回が記録を読んだ後に、新しい回が復旧を知らせて記録を消す。
		// 遅れた回は、古い結果のまとめを送らず、異常の記録を書き戻さない。
		w.afterNextRead = func() {
			w.scene = healthy
			w.check()
		}
		checker := &LiveStreamChecker{repository: w, alertOwnerBot: w, now: func() time.Time { return w.now }}
		before := len(w.sent)
		checker.Report(t.Context(), CheckResult{problem: problemNoBroadcast, description: "配信中のライブ配信が見つかりません"})
		sent := w.sent[before:]
		require.Len(t, sent, 1)
		assert.Contains(t, sent[0], "正常に戻りました")
		assert.Equal(t, repository.LiveStreamWatchStateDoc{}, w.state)
	})
}

// 送れなかった初報は、送っている間にほかの回が別の欄を書き換えても、次の回に送り直す。ほかの回が書いた欄は消さない。
func TestReportRetriesUndeliveredNoticeWhenAnotherRunUpdatesAnotherField(t *testing.T) {
	w := newWatch(t)
	assert.Empty(t, w.run(noBroadcast, 5))
	// 10:05 の初報を送っている間に、重なった別の回が確認に失敗し、確認の失敗の始まりを記録する。初報は届かない。
	w.sendErr = errSynthetic
	w.duringNextSend = func() {
		w.scene = apiDown
		w.check()
		w.scene = noBroadcast
	}
	w.check()
	assert.Empty(t, w.sent)
	assert.Equal(t, 0, w.state.Problem.Count, "送れなかった初報は、知らせていない記録に戻す")
	assert.Equal(t, w.now, w.state.CheckFailure.Since, "ほかの回が書いた確認の失敗の始まりは残す")

	w.sendErr = nil
	w.now = w.now.Add(time.Minute)
	sent := w.run(noBroadcast, 1)
	require.Len(t, sent, 1, "次の回に初報を送り直す")
	assert.Contains(t, sent[0], "10:06 配信監視: 配信中のライブ配信が見つかりません。異常が6分続いています")
}

// 記録が矛盾していたときの知らせを送れなかったら、送っている間にほかの回が別の欄を書き換えても、その知らせを送り直す。
func TestReportWithBrokenRecordRetriesUndeliveredNoticeWhenAnotherRunUpdatesAnotherField(t *testing.T) {
	w := newWatch(t)
	w.state = repository.LiveStreamWatchStateDoc{Problem: repository.LiveStreamWatchNotice{Count: -1, Since: w.now}, SavedAt: w.now}
	w.scene = noBroadcast
	w.sendErr = errSynthetic
	w.duringNextSend = func() {
		w.scene = apiDown
		w.check()
		w.scene = noBroadcast
	}
	w.check()
	assert.Empty(t, w.sent)
	assert.Equal(t, w.now, w.state.CheckFailure.Since, "ほかの回が書いた確認の失敗の始まりは残す")
	assert.Equal(t, 0, w.state.Problem.Count, "送れなかった知らせは、知らせていない記録に戻す")

	w.sendErr = nil
	w.now = w.now.Add(time.Minute)
	sent := w.run(noBroadcast, 6)
	require.Len(t, sent, 1, "知らせを送り直す")
	assert.Contains(t, sent[0], "配信中のライブ配信が見つかりません")
}

// 送れなかった通知の記録を戻すとき、送っている間にほかの回が後の時刻で保存していたら、保存の時刻を前に戻さない。
func TestReportRevertKeepsLaterSavedAtOfAnotherRun(t *testing.T) {
	w := newWatch(t)
	assert.Empty(t, w.run(noBroadcast, 5))
	// 10:05 の初報を送っている間に、10:06 に始まった別の回が確認に失敗し、10:06 の記録を保存する。初報は届かない。
	w.sendErr = errSynthetic
	w.duringNextSend = func() {
		w.now = w.now.Add(time.Minute)
		w.scene = apiDown
		w.check()
		w.scene = noBroadcast
		w.now = w.now.Add(-time.Minute)
	}
	w.check()
	require.Empty(t, w.sent)
	assert.Equal(t, 0, w.state.Problem.Count, "送れなかった初報は、知らせていない記録に戻す")
	assert.Equal(t, w.now.Add(time.Minute), w.state.SavedAt, "ほかの回が保存した後の時刻を残す")
}

// 保存できた記録が矛盾していたり、未来の時刻だったりするときは、記録がないものとしてすぐに知らせ、記録を作り直す。
func TestReportDiscardsInconsistentState(t *testing.T) {
	now := newWatch(t).now
	valid := repository.LiveStreamWatchNotice{Since: now.Add(-time.Hour), LastNotifiedAt: now.Add(-10 * time.Minute), NotifiedKind: "no_broadcast", Count: 1}
	with := func(edit func(*repository.LiveStreamWatchNotice)) repository.LiveStreamWatchStateDoc {
		notice := valid
		edit(&notice)
		return repository.LiveStreamWatchStateDoc{Problem: notice, SavedAt: now.Add(-10 * time.Minute)}
	}
	states := map[string]repository.LiveStreamWatchStateDoc{
		"始まりが未来": with(func(n *repository.LiveStreamWatchNotice) {
			n.Since, n.LastNotifiedAt = now.Add(time.Hour), now.Add(time.Hour)
		}),
		"通知の時刻が未来":  with(func(n *repository.LiveStreamWatchNotice) { n.LastNotifiedAt = now.AddDate(1, 0, 0) }),
		"始まりがない":    with(func(n *repository.LiveStreamWatchNotice) { n.Since = time.Time{} }),
		"通知の時刻がない":  with(func(n *repository.LiveStreamWatchNotice) { n.LastNotifiedAt = time.Time{} }),
		"始まりより前の通知": with(func(n *repository.LiveStreamWatchNotice) { n.LastNotifiedAt = n.Since.Add(-time.Minute) }),
		"回数が負":      with(func(n *repository.LiveStreamWatchNotice) { n.Count = -1 }),
		"保存の時刻がない":  {Problem: valid},
		"保存の時刻が未来":  {Problem: valid, SavedAt: now.Add(time.Hour)},
		"確認の失敗が未来":  {CheckFailure: repository.LiveStreamWatchNotice{Since: now.Add(time.Hour)}, SavedAt: now},
	}
	for name, state := range states {
		t.Run(name, func(t *testing.T) {
			w := newWatch(t)
			w.state = state
			sent := w.run(noBroadcast, 20)
			require.Len(t, sent, 1)
			assert.Contains(t, sent[0], "10:00 配信監視: 配信中のライブ配信が見つかりません。監視の記録を使えないため")

			w = newWatch(t)
			w.state = state
			assert.Empty(t, w.run(healthy, 5))
			assert.Equal(t, repository.LiveStreamWatchStateDoc{}, w.state)
		})
	}
	t.Run("矛盾のない記録は引き継ぐ", func(t *testing.T) {
		w := newWatch(t)
		w.state = with(func(*repository.LiveStreamWatchNotice) {})
		assert.Empty(t, w.run(noBroadcast, 20))
	})
}

// 監視そのものが1日以上止まっていたら、前の異常を引き継がず、新しい異常として数え直す。
func TestReportDoesNotCarryOverExpiredState(t *testing.T) {
	w := newWatch(t)
	w.run(noBroadcast, 10)
	w.now = w.now.Add(25 * time.Hour)
	sent := w.run(noBroadcast, 10)
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0], "異常が5分続いています（12/18 11:10から）")

	w.now = w.now.Add(25 * time.Hour)
	assert.Empty(t, w.run(healthy, 5), "直った時刻が分からない異常の復旧は知らせない")
	assert.Equal(t, repository.LiveStreamWatchStateDoc{}, w.state)
}

// 送信の失敗が1日を超えて続いても、監視は動いているので、異常の始まりの時刻を保つ。
func TestReportKeepsStateWhileUndelivered(t *testing.T) {
	w := newWatch(t)
	w.sendErr = errSynthetic
	w.run(noBroadcast, 30*60)
	w.sendErr = nil
	sent := w.run(noBroadcast, 1)
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0], "異常が30時間0分続いています（12/17 10:00から）")
}

// 記録の読み取りが返ってこなくても、残りの猶予の中で通知を送る。送信が長引いても、知らせたことを保存する時間は残す。
func TestReportLeavesTimeToSendAndSaveWhenStateReadHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWatch(t)
		w.readHangs = true
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		checker := &LiveStreamChecker{repository: w, alertOwnerBot: w, now: func() time.Time { return w.now }}

		checker.Report(ctx, CheckResult{problem: problemNoBroadcast, description: "配信中のライブ配信が見つかりません"})

		require.Len(t, w.sent, 1)
		assert.Equal(t, 5*time.Second-stateTimeout-stateSaveReserve, w.sendTimeLeft)
	})
}

func TestFormatDuration(t *testing.T) {
	assert.Equal(t, "1分未満", formatDuration(59*time.Second))
	assert.Equal(t, "35分", formatDuration(35*time.Minute))
	assert.Equal(t, "1時間10分", formatDuration(70*time.Minute))
}
