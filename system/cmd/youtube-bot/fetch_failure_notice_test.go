package main

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"google.golang.org/api/youtube/v3"

	"app.modules/core/repository"
)

// 取得位置の読み取りでもチャットの取得でも、失敗が続く間の通知は2回目の初報と間隔をあけたまとめだけにし、直ったら1回知らせる。
func TestChatLoopLimitsFetchFailureNotices(t *testing.T) {
	const outage = 70 * time.Minute
	errFetch := errors.New("synthetic failure")

	targets := map[string]struct {
		name   string
		inject func(app *fakeChatApp, fetch func() error)
	}{
		"チャットの取得位置の読み取り": {"チャットの取得位置の読み取り", func(app *fakeChatApp, fetch func() error) { app.getToken = fetch }},
		"チャットの取得": {"チャットの取得", func(app *fakeChatApp, fetch func() error) {
			app.list = func() ([]*youtube.LiveChatMessage, error) { return nil, fetch() }
		}},
	}
	for testName, target := range targets {
		t.Run(testName, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { // 時計は 2000-01-01 09:00 JST から始まる
				stopCtx, stop := context.WithCancel(t.Context())
				defer stop()
				app := &fakeChatApp{}
				start := time.Now()
				var attempts []time.Time
				target.inject(app, func() error {
					attempts = append(attempts, time.Now())
					if time.Since(start) < outage {
						return errFetch
					}
					return nil
				})
				time.AfterFunc(outage+30*time.Minute, stop)

				newTestLoop(app).run(context.WithoutCancel(stopCtx), stopCtx)

				assert.Equal(t, []string{
					target.name + "に2回続けて失敗しました。自動で再試行を続けます。失敗が続く間は約30分ごとに、復旧したら1回お知らせします。最新のエラー",
					target.name + "に失敗し続けています（33分経過・連続33回・1/1 09:00から）。最新のエラー",
					target.name + "に失敗し続けています（1時間3分経過・連続39回・1/1 09:00から）。最新のエラー",
				}, app.ownerWithErr)
				assert.Equal(t, []string{
					target.name + "が復旧しました。失敗していた時間は1時間13分です（1/1 09:00から1/1 10:13まで、40回）。",
				}, app.owner)
				for i := 1; i <= 40; i++ {
					want := time.Duration(CalculateRetryIntervalSec(RetryIntervalCalculationBase, i)) * time.Second
					assert.Equal(t, want, attempts[i].Sub(attempts[i-1]), "%d回目の失敗のあとの待ち時間", i)
				}
			})
		})
	}
}

// 1回だけの失敗は、繰り返しても知らせない。
func TestChatLoopIgnoresSingleFetchFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()
		app := &fakeChatApp{}
		app.list = func() ([]*youtube.LiveChatMessage, error) {
			if app.lists%2 == 1 {
				return nil, errors.New("synthetic failure")
			}
			return nil, nil
		}
		time.AfterFunc(time.Hour, stop)

		newTestLoop(app).run(context.WithoutCancel(stopCtx), stopCtx)

		assert.Greater(t, app.lists, 100)
		assert.Empty(t, app.ownerWithErr)
		assert.Empty(t, app.owner)
	})
}

// 取得位置の読み取りとチャットの取得が交互に失敗するときは、それぞれの連続失敗として別々に数える。
// 読み取りは次の周回で直るため知らせず、一度も成功しないチャットの取得だけを知らせる。
func TestChatLoopCountsAlternatingFetchFailuresSeparately(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()
		const outage = 10 * time.Minute
		errFetch := errors.New("synthetic failure")
		start := time.Now()
		failing := func() bool { return time.Since(start) < outage }
		app := &fakeChatApp{}
		app.getToken = func() error {
			if failing() && app.tokenReads%2 == 1 {
				return errFetch
			}
			return nil
		}
		app.list = func() ([]*youtube.LiveChatMessage, error) {
			if failing() {
				return nil, errFetch
			}
			return nil, nil
		}
		time.AfterFunc(2*outage, stop)

		newTestLoop(app).run(context.WithoutCancel(stopCtx), stopCtx)

		if assert.Len(t, app.ownerWithErr, 1) {
			assert.Contains(t, app.ownerWithErr[0], "チャットの取得に2回続けて失敗しました")
		}
		if assert.Len(t, app.owner, 1) {
			assert.Contains(t, app.owner[0], "チャットの取得が復旧しました")
		}
	})
}

// 復旧したあとの失敗は新しく数え、初報から知らせる。すぐ直った失敗の時間は「1分未満」と書く。
func TestFetchFailureNoticeStartsOverAfterRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		app := &fakeChatApp{}
		notice := fetchFailureNotice{app: app, name: "チャットの取得"}
		for range 2 {
			notice.failed(t.Context(), errors.New("synthetic failure"))
			notice.failed(t.Context(), errors.New("synthetic failure"))
			time.Sleep(10 * time.Second)
			notice.succeeded(t.Context(), time.Now())
			notice.succeeded(t.Context(), time.Now())
		}

		assert.Len(t, app.ownerWithErr, 2)
		assert.Len(t, app.owner, 2)
		assert.Contains(t, app.owner[1], "1分未満")
	})
}

// YouTube の不調で取得に失敗し続けても、再試行のたびに、動いていることを配信監視へ伝える（間隔は最長5分）。
// 取得できている間は取得位置の保存に相乗りするので、書き込みを増やさない。
func TestChatLoopMarksBotActiveOnlyWhileFetchFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()
		const outage = 6 * time.Hour
		start, last := time.Now(), time.Now()
		failures := 0
		app := &fakeChatApp{}
		app.list = func() ([]*youtube.LiveChatMessage, error) {
			assert.Equal(t, failures, app.activeMarks)
			assert.LessOrEqual(t, time.Since(last), MaxRetryIntervalSeconds*time.Second)
			last = time.Now()
			if time.Since(start) < outage {
				failures++
				return nil, errSynthetic
			}
			return nil, nil
		}
		time.AfterFunc(outage+time.Hour, stop)

		newTestLoop(app).run(context.WithoutCancel(stopCtx), stopCtx)

		assert.Positive(t, failures)
		assert.Greater(t, app.lists, failures+100)
		assert.Equal(t, failures, app.activeMarks)
	})
}

type blockingReadChatApp struct {
	fakeChatApp
	unblockAt time.Time
}

func (a *blockingReadChatApp) GetLiveChatPosition(ctx context.Context) (repository.LiveChatPosition, error) {
	a.tokenReads++
	if wait := time.Until(a.unblockAt); wait > 0 {
		select {
		case <-ctx.Done():
			return repository.LiveChatPosition{}, ctx.Err() //nolint:wrapcheck // テスト用の偽物
		case <-time.After(wait):
		}
	}
	return repository.LiveChatPosition{LiveChatID: "chat", PageToken: "token"}, nil
}

// 取得位置の読み取りが応答を返さず待ち続けても、期限切れで失敗して再試行し、2回目で初報・復旧時に1回通知する。
func TestChatLoopTimesOutAndNotifiesWhenPositionReadBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()
		const outage = 5 * time.Minute
		app := &blockingReadChatApp{unblockAt: time.Now().Add(outage)}
		time.AfterFunc(outage+2*time.Minute, stop)

		newTestLoop(app).run(context.WithoutCancel(stopCtx), stopCtx)

		if assert.Len(t, app.ownerWithErr, 1, "2回目の期限切れで初報を1回送る") {
			assert.Contains(t, app.ownerWithErr[0], "チャットの取得位置の読み取りに2回続けて失敗しました")
		}
		if assert.Len(t, app.owner, 1, "復旧後に1回だけ通知する") {
			assert.Contains(t, app.owner[0], "チャットの取得位置の読み取りが復旧しました")
		}
	})
}

// 取得位置の読み取りが応答しない間に停止を頼まれたら、期限を待たずに終わり、読み取りの中断を失敗として知らせない。
func TestChatLoopStopsImmediatelyWhilePositionReadBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()
		// 1回目の期限切れのあと、2回目の読み取りが期限の途中で止まっているときに停止を頼む。
		stopAt := readPositionTimeout + 10*time.Second
		app := &blockingReadChatApp{unblockAt: time.Now().Add(time.Hour)}
		time.AfterFunc(stopAt, stop)

		start := time.Now()
		newTestLoop(app).run(context.WithoutCancel(stopCtx), stopCtx)

		assert.Equal(t, stopAt, time.Since(start))
		assert.Equal(t, 2, app.tokenReads)
		assert.Zero(t, app.lists)
		assert.Empty(t, app.ownerWithErr)
		assert.Empty(t, app.owner)
		assert.Empty(t, app.liveChat)
	})
}
