package guardians

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
)

// newBotWatch は、配信も Bot も正常に1時間動いたあとの監視を返す。最後に Bot が動いたのは 10:59（の10秒前）。
func newBotWatch(t *testing.T) *watch {
	w := newWatch(t)
	w.botRunning = true
	require.Empty(t, w.run(healthy, 60))
	require.Zero(t, w.saves)
	w.botRunning = false
	return w
}

func TestBotStoppedNoticeTellsWhatToDo(t *testing.T) {
	w := newBotWatch(t)
	assert.Empty(t, w.run(healthy, 9))

	sent := w.run(healthy, 21)

	require.Len(t, sent, 1)
	assert.Equal(t, "11:09 配信監視: Bot が止まっているようです。最後に動いてから10分たちました（12/17 10:58）。視聴者は入室も退室もできません。"+
		"配信用 PC で Bot の画面を開き、止まっていれば起動し直してください。"+
		"動いているように見えるときは、PC がインターネットにつながっているかを確かめ、Bot を一度止めてから起動し直してください。"+
		"続く間は間隔を空けて（次は約30分後）、直ったら1回知らせます。", sent[0])

	w.botRunning = true
	sent = w.run(healthy, 60)
	assert.Equal(t, []string{"11:30 配信監視: Bot がまた動き始めました。止まっていた時間は約29分です（12/17 11:01ごろから12/17 11:30まで）。"}, sent)
	assert.Equal(t, repository.LiveStreamWatchStateDoc{}, w.state)
}

// 入れ替えと、YouTube の不調で取得に失敗し続ける Bot（再試行のたびに最長5分おきで記録する）では知らせない。
func TestBotShortGapsAreIgnored(t *testing.T) {
	for name, gap := range map[string]int{"入れ替えの3分": 3, "再試行の待ちと通信の期限": 7} {
		t.Run(name, func(t *testing.T) {
			w := newBotWatch(t)
			for range 100 {
				w.botRunning = false
				assert.Empty(t, w.run(healthy, gap))
				w.botRunning = true
				assert.Empty(t, w.run(healthy, 1))
			}
			assert.Equal(t, repository.LiveStreamWatchStateDoc{}, w.state)
		})
	}
}

func TestBotStoppedForFiveDaysBacksOff(t *testing.T) {
	w := newBotWatch(t)

	sent := w.run(healthy, 5*24*60)

	// 初報のあと30分・1時間・2時間…と延び、最後は1日1回。1日以上前の記録しかなくても続ける。
	require.Len(t, sent, 10)
	assert.Contains(t, sent[9], "最後に動いてから")
	assert.Contains(t, sent[9], "次は約24時間後")
	assert.Less(t, w.saves, 150)

	w.botRunning = true
	assert.Len(t, w.run(healthy, 60), 1)
}

func TestBotIsNotJudgedWithoutBroadcastOrUse(t *testing.T) {
	t.Run("配信していない", func(t *testing.T) {
		w := newBotWatch(t)
		for _, message := range w.run(noBroadcast, 12*60) {
			assert.NotContains(t, message, "Bot")
		}
		// 配信を始めてから Bot を起動するまでの間は、前の記録が古くても待つ。
		assert.Len(t, w.run(healthy, 7), 1) // 配信の復旧
		w.botRunning = true
		assert.Empty(t, w.run(healthy, 60))
	})
	t.Run("知らせたあとで配信を終えた", func(t *testing.T) {
		w := newBotWatch(t)
		require.Len(t, w.run(healthy, 15), 1)
		for _, message := range w.run(noBroadcast, 5*60) {
			assert.NotContains(t, message, "Bot")
		}
		sent := w.run(healthy, 20) // Bot を起動し忘れている
		require.Len(t, sent, 2)
		assert.Contains(t, sent[0], "正常に戻りました")
		assert.Contains(t, sent[1], "16:23 配信監視: Bot が止まっているようです")
	})
	t.Run("Bot を使っていない環境の配信", func(t *testing.T) {
		w := newWatch(t)
		w.botActiveAt = w.now.Add(-25 * time.Hour)
		assert.Empty(t, w.run(healthy, 24*60))
	})
	t.Run("時刻を残さない版の Bot", func(t *testing.T) {
		assert.Empty(t, newWatch(t).run(healthy, 24*60))
	})
}

// 配信の切り替えの短い空白では、Bot の停止を数え直さない。
func TestBotStoppedSurvivesShortBroadcastGap(t *testing.T) {
	w := newBotWatch(t)
	assert.Empty(t, w.run(healthy, 3))
	assert.Empty(t, w.run(noBroadcast, 4))
	sent := w.run(healthy, 3)
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0], "11:09 配信監視: Bot が止まっているようです")
}

// 配信の異常・監視の不調・Bot の停止は、同時に起きてもそれぞれ知らせ、それぞれの復旧で終わる。
func TestBotStoppedIsIndependentOfOtherProblems(t *testing.T) {
	t.Run("配信の入力も止まった", func(t *testing.T) {
		w := newBotWatch(t)
		sent := w.run(stopped, 15)
		require.Len(t, sent, 2)
		assert.Contains(t, sent[0], "配信の入力に異常があります")
		assert.Contains(t, sent[1], "Bot が止まっているようです")

		sent = w.run(healthy, 5) // 配信だけ直った
		require.Len(t, sent, 1)
		assert.Contains(t, sent[0], "配信監視: 正常に戻りました")

		w.botRunning = true
		sent = w.run(healthy, 5)
		require.Len(t, sent, 1)
		assert.Contains(t, sent[0], "Bot がまた動き始めました")
	})
	t.Run("監視もできない", func(t *testing.T) {
		w := newBotWatch(t)
		sent := w.run(apiDown, 35)
		require.Len(t, sent, 2)
		assert.Contains(t, sent[0], "Bot が止まっているようです")
		assert.Contains(t, sent[1], "監視ができていません")
	})
	t.Run("監視だけできない", func(t *testing.T) {
		w := newBotWatch(t)
		w.botRunning = true
		sent := w.run(apiDown, 35)
		require.Len(t, sent, 1)
		assert.Contains(t, sent[0], "監視ができていません")
	})
}

func TestBotStoppedWhenStateIsUnavailable(t *testing.T) {
	failures := map[string]struct {
		fail       func(w *watch, err error)
		recoveries int
	}{
		// どちらも知らせた記録が残っていないので、復旧は知らせられない（読めない回は、ほかの記録を消さないよう書き換えない）。
		"読めない":   {func(w *watch, err error) { w.readErr = err }, 0},
		"保存できない": {func(w *watch, err error) { w.saveErr = err }, 0},
	}
	for name, tt := range failures {
		t.Run(name, func(t *testing.T) {
			w := newBotWatch(t)
			tt.fail(w, errSynthetic)
			assert.Empty(t, w.run(healthy, 9), "記録を使えなくても、入れ替えの数分では知らせない")
			sent := w.run(healthy, 3)
			require.Len(t, sent, 3, "気づけないより、重ねて知らせる")
			assert.Contains(t, sent[0], "11:09 配信監視: Bot が止まっているようです")
			assert.Contains(t, sent[0], "監視の記録を使えないため")

			tt.fail(w, nil)
			w.botRunning = true
			recovered := w.run(healthy, 30)
			require.Len(t, recovered, tt.recoveries)
			for _, message := range recovered {
				assert.Contains(t, message, "Bot がまた動き始めました")
			}
			assert.Equal(t, repository.LiveStreamWatchStateDoc{}, w.state)
		})
	}

	t.Run("配信の異常と同時", func(t *testing.T) {
		w := newBotWatch(t)
		w.now = w.now.Add(20 * time.Minute)
		w.readErr = errSynthetic
		sent := w.run(stopped, 1)
		require.Len(t, sent, 2)
		assert.Contains(t, sent[0], "監視の記録を使えないため")
		assert.Contains(t, sent[1], "Bot が止まっているようです")
		assert.Zero(t, w.saves, "読めない回は記録を書き換えない")
	})
}

func TestBotStoppedNoticeIsRetriedWhenUndelivered(t *testing.T) {
	w := newBotWatch(t)
	w.sendErr = errSynthetic
	assert.Empty(t, w.run(healthy, 20))
	w.sendErr = nil
	assert.Len(t, w.run(healthy, 10), 1)
}

// 停止を数え始めた後に Bot が動いた回を、監視の記録の保存の失敗で取りこぼしても、古い候補から初報を送らない。
// 初報は、最後に動いてから10分たってから送る。
func TestBotStoppedCountsFromLatestActivityWhenStateSavesWereMissed(t *testing.T) {
	w := newBotWatch(t)
	assert.Empty(t, w.run(healthy, 5)) // 11:00〜11:04。11:01 に停止の候補を記録する
	require.False(t, w.state.BotStopped.Since.IsZero())

	w.botActiveAt = w.now.Add(-10 * time.Second) // 11:04:50 に、取得に失敗した Bot が動作を記録した
	w.saveErr = errSynthetic
	assert.Empty(t, w.run(healthy, 2)) // 11:05・11:06 は、候補を消した記録を保存できない
	w.saveErr = nil

	assert.Empty(t, w.run(healthy, 8), "最後に動いてから10分たつまで知らせない")
	sent := w.run(healthy, 1)
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0], "11:15 配信監視: Bot が止まっているようです。最後に動いてから10分たちました（12/17 11:04）")
}

// 枠のない状態が続いた長さは、通知の記録と別に数える。ほかの異常を知らせた後に配信を終えても、次の配信の始めに停止を誤報しない。
// 短い空白なら、ほかの異常の後でも、停止の数えを引き継ぐ。
func TestBotStoppedTracksNoBroadcastIndependentlyOfOtherNotices(t *testing.T) {
	t.Run("入力の異常を知らせた後に配信を終えた", func(t *testing.T) {
		w := newBotWatch(t)       // Bot は 10:58:50 から止まっていて、11:01 から停止を数えている
		sent := w.run(stopped, 7) // 11:05 に入力の異常を知らせる
		require.Len(t, sent, 1)
		assert.Contains(t, sent[0], "配信の入力に異常があります")

		// 配信を終えた。枠がないことはまだ通知していない（入力の異常の通知から30分たっていない）。
		for _, message := range w.run(noBroadcast, 15) {
			assert.NotContains(t, message, "Bot")
		}

		sent = w.run(healthy, 1) // 次の配信を始めた
		require.Len(t, sent, 1)
		assert.Contains(t, sent[0], "正常に戻りました")
		assert.Empty(t, w.run(healthy, 7), "配信を始めてから Bot を起動するまでの間は待つ")
		w.botRunning = true
		assert.Empty(t, w.run(healthy, 30))
	})
	t.Run("入力の異常の後の短い空白", func(t *testing.T) {
		w := newBotWatch(t) // Bot は 10:58:50 から止まっている
		sent := w.run(stopped, 7)
		require.Len(t, sent, 1)
		assert.Empty(t, w.run(noBroadcast, 3), "短い空白では、停止の数えを捨てない")
		sent = w.run(healthy, 1)
		require.Len(t, sent, 2)
		assert.Contains(t, sent[0], "正常に戻りました")
		assert.Contains(t, sent[1], "11:10 配信監視: Bot が止まっているようです")
	})
}
