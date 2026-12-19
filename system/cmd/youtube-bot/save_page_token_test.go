package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/youtube/v3"

	"app.modules/core/repository"
	"app.modules/core/workspaceapp"
	"app.modules/core/youtubebot"
)

type saveOutcome int

const (
	saveSucceeds    saveOutcome = iota
	saveFails                   // 保存されず、エラーが返る
	saveLosesReply              // 保存されたのに、エラーが返る
	numSaveOutcomes             // 結果の種類の数
)

// pagesInSavedChat は、savedChat の発言があるページの数。
const pagesInSavedChat = 3

var errSynthetic = errors.New("synthetic failure")

// savedChat は、取得位置を保存し、同じ位置からは同じページを返す chatApp。Bot を作り直しても position と発言は残る。
// 取得位置 "n" は n 番目のページを指し、1ページに2件の発言がある。
type savedChat struct {
	fakeChatApp
	position repository.LiveChatPosition
	outcomes []saveOutcome // 保存の結果。使い切ったら成功する
	dieAt    int           // この回数目の保存の直後に、Bot が落ちる（0 なら落ちない）
	saves    int
	onSave   func() // 保存の応答が返る直前に呼ぶ
	// publishedAt は、発言の投稿時刻。設定しないと、取得した時刻（いま投稿された発言）になる。
	publishedAt time.Time
}

func newSavedChat(outcomes ...saveOutcome) *savedChat {
	return &savedChat{position: repository.LiveChatPosition{LiveChatID: "chat", PageToken: "0"}, outcomes: outcomes}
}

func (c *savedChat) GetLiveChatPosition(context.Context) (repository.LiveChatPosition, error) {
	return c.position, nil
}

func (c *savedChat) SaveLiveChatPosition(_ context.Context, position repository.LiveChatPosition) error {
	outcome := saveSucceeds
	if c.saves < len(c.outcomes) {
		outcome = c.outcomes[c.saves]
	}
	c.saves++
	if outcome != saveFails {
		c.position = position
	}
	if c.saves == c.dieAt {
		panic("the bot is killed")
	}
	if c.onSave != nil {
		c.onSave()
	}
	if outcome != saveSucceeds {
		return errSynthetic
	}
	return nil
}

func (c *savedChat) ListLiveChatMessages(_ context.Context, position repository.LiveChatPosition) (youtubebot.LiveChatPage, error) {
	page, err := strconv.Atoi(position.PageToken)
	if err != nil {
		return youtubebot.LiveChatPage{}, fmt.Errorf("unexpected token: %w", err)
	}
	if page >= pagesInSavedChat {
		return youtubebot.LiveChatPage{Next: position}, nil
	}
	position.PageToken = strconv.Itoa(page + 1)
	published := c.publishedAt
	if published.IsZero() {
		published = time.Now()
	}
	return youtubebot.LiveChatPage{Messages: textMessagesPublishedAt(published, messagesOfPage(page)...), Next: position}, nil
}

func messagesOfPage(page int) []string {
	return []string{fmt.Sprintf("%d-1", page), fmt.Sprintf("%d-2", page)}
}

func messagesOfPages(from, to int) []string {
	var messages []string
	for page := from; page < to; page++ {
		messages = append(messages, messagesOfPage(page)...)
	}
	return messages
}

// runFor は、Bot を d だけ動かしてから停止の合図で止める。途中で落ちたときは、そこで戻る。
func (c *savedChat) runFor(t *testing.T, d time.Duration) (killed bool) {
	t.Helper()
	stopCtx, stop := context.WithCancel(t.Context())
	defer stop()
	defer time.AfterFunc(d, stop).Stop()
	defer func() { killed = recover() != nil }()
	newTestLoop(c).run(context.WithoutCancel(stopCtx), stopCtx)
	return false
}

// forEachSaveOutcomes は、3回の保存の結果のすべての組み合わせで f を呼ぶ。
func forEachSaveOutcomes(t *testing.T, f func(t *testing.T, outcomes []saveOutcome)) {
	t.Helper()
	for i := range numSaveOutcomes * numSaveOutcomes * numSaveOutcomes {
		outcomes := []saveOutcome{i / numSaveOutcomes / numSaveOutcomes, i / numSaveOutcomes % numSaveOutcomes, i % numSaveOutcomes}
		t.Run(fmt.Sprint(outcomes), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { f(t, outcomes) })
		})
	}
}

// 取得位置の保存がどのように失敗しても、動き続けている Bot は、どの発言もちょうど1回、順番どおりに処理する。
func TestChatLoopProcessesEachMessageOnceWhenSavingPageTokenFails(t *testing.T) {
	forEachSaveOutcomes(t, func(t *testing.T, outcomes []saveOutcome) {
		chat := newSavedChat(outcomes...)

		chat.runFor(t, time.Hour)

		assert.Equal(t, messagesOfPages(0, pagesInSavedChat), chat.processed)
	})
}

// 保存の直後にいつ落ちても、次の起動で同じ発言を二度処理しない。失われるのは、保存したのに処理を始めていない1ページだけ。
func TestChatLoopNeverRepeatsMessagesWhenKilledAfterSavingPageToken(t *testing.T) {
	forEachSaveOutcomes(t, func(t *testing.T, outcomes []saveOutcome) {
		for dieAt := 1; dieAt <= len(outcomes)+1; dieAt++ {
			chat := newSavedChat(outcomes...)
			chat.dieAt = dieAt
			assert.True(t, chat.runFor(t, time.Hour))
			processedPages := len(chat.processed) / 2
			savedPage, err := strconv.Atoi(chat.position.PageToken)
			assert.NoError(t, err)

			chat.runFor(t, time.Hour)

			want := append(messagesOfPages(0, processedPages), messagesOfPages(savedPage, pagesInSavedChat)...)
			assert.Equal(t, want, chat.processed, "%d回目の保存の直後に落ちたとき", dieAt)
			assert.LessOrEqual(t, savedPage-processedPages, 1)
		}
	})
}

// 何回目の保存のあとに停止の合図を受けても、再起動をまたいで、どの発言もちょうど1回処理する。
func TestChatLoopKeepsUnprocessedPageWhenStoppedAfterAnySaveOutcome(t *testing.T) {
	forEachSaveOutcomes(t, func(t *testing.T, outcomes []saveOutcome) {
		for stopAt := 1; stopAt <= len(outcomes); stopAt++ {
			chat := newSavedChat(outcomes[:stopAt]...)
			stopCtx, stop := context.WithCancel(t.Context())
			chat.onSave = func() {
				if chat.saves == stopAt {
					stop()
				}
			}
			newTestLoop(chat).run(context.WithoutCancel(stopCtx), stopCtx)
			stop()
			chat.onSave = nil

			chat.runFor(t, time.Hour)

			assert.Equal(t, messagesOfPages(0, pagesInSavedChat), chat.processed, "%d回目の保存のあとに停止したとき", stopAt)
		}
	})
}

// 保存できない間に停止の合図を受けたら、発言を処理せずに終わり、次の起動で1回だけ処理する。
func TestChatLoopLeavesPageForNextStartWhenStoppedWhileSavingFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		chat := newSavedChat(slices.Repeat([]saveOutcome{saveFails}, 1000)...)

		chat.runFor(t, 10*time.Minute)

		assert.Empty(t, chat.processed)
		if assert.Len(t, chat.ownerWithErr, 1, "保存の失敗が続く間の通知も間引く") {
			assert.Contains(t, chat.ownerWithErr[0], "チャットの取得位置の保存に2回続けて失敗しました。直るまで、全コマンドの処理を止めています。自動で再試行を続けます。")
		}

		chat.outcomes = nil
		chat.runFor(t, time.Hour)

		assert.Equal(t, messagesOfPages(0, pagesInSavedChat), chat.processed)
	})
}

// 取得位置の保存を待つ間に投稿された発言は、保存が直った後のページでも、遅れて処理する印を付けて処理する。
// 保存を待つ間に席の人が替わっても、席番号で相手を指す処分を実行できない状態にするため。
// 印は発言の投稿時刻で決めるので、保存に1回で成功した後続のページの古い発言にも付く。
func TestChatLoopMarksMessagesPostedWhileSaveWasFailingAsDelayedAfterRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		chat := newSavedChat(slices.Repeat([]saveOutcome{saveFails}, 30)...)
		chat.publishedAt = time.Now() // 保存の失敗が始まる前後に投稿された発言
		occupant := "A"
		chat.onSave = func() { occupant = "B" } // 保存を待つ間に、12番席の人が替わる
		var occupantWhenProcessed []string
		chat.process = func(string) { occupantWhenProcessed = append(occupantWhenProcessed, occupant) }

		chat.runFor(t, time.Hour)

		assert.Equal(t, messagesOfPages(0, pagesInSavedChat), chat.processed)
		assert.Equal(t, messagesOfPages(0, pagesInSavedChat), chat.delayed, "回復後に1回で保存できたページ（1ページ目以降）の古い発言にも印が付く")
		assert.Equal(t, "B", occupantWhenProcessed[0], "処理の時点では、席の人は替わっている")
	})
}

// 保存の失敗中に止めて、再起動してから取り直したページの古い発言にも、遅れて処理する印を付ける。
func TestChatLoopMarksOldMessagesAsDelayedAfterRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		chat := newSavedChat(slices.Repeat([]saveOutcome{saveFails}, 1000)...)
		chat.publishedAt = time.Now()
		chat.runFor(t, 10*time.Minute)
		assert.Empty(t, chat.processed)

		chat.outcomes = nil
		chat.runFor(t, time.Hour)

		assert.Equal(t, messagesOfPages(0, pagesInSavedChat), chat.processed)
		assert.Equal(t, chat.processed, chat.delayed)
	})
}

// 投稿からの時間が短い発言には、保存の失敗のあとでも、印を付けない。新しい処分コマンドは今までどおり実行される。
func TestChatLoopDoesNotMarkFreshMessagesAsDelayedAfterSaveFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		chat := newSavedChat(saveFails, saveFails)

		chat.runFor(t, time.Hour)

		assert.Equal(t, messagesOfPages(0, pagesInSavedChat), chat.processed)
		assert.Empty(t, chat.delayed)
	})
}

// 投稿から delayedMessageThreshold を超えた発言を遅れているとする。投稿時刻が取れない、または解析できないときも遅れているとする。
func TestChatMessageIsDelayed(t *testing.T) {
	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)
	message := func(publishedAt string) *youtube.LiveChatMessage {
		return &youtube.LiveChatMessage{Snippet: &youtube.LiveChatMessageSnippet{PublishedAt: publishedAt}}
	}
	tests := []struct {
		name    string
		message *youtube.LiveChatMessage
		want    bool
	}{
		{"いま投稿された", message(now.Format(time.RFC3339Nano)), false},
		{"しきい値ちょうど", message(now.Add(-delayedMessageThreshold).Format(time.RFC3339Nano)), false},
		{"しきい値を1秒超えた", message(now.Add(-delayedMessageThreshold - time.Second).Format(time.RFC3339Nano)), true},
		{"時計のずれで未来の時刻", message(now.Add(time.Minute).Format(time.RFC3339Nano)), false},
		{"時刻が空", message(""), true},
		{"時刻を解析できない", message("yesterday"), true},
		{"スニペットがない", &youtube.LiveChatMessage{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, chatMessageIsDelayed(tt.message, now))
		})
	}
}

// 保存で待たなければ、どの発言にも印を付けない。
func TestChatLoopDoesNotMarkMessagesAsDelayedWhenSaveSucceeds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		chat := newSavedChat()

		chat.runFor(t, time.Hour)

		assert.Equal(t, messagesOfPages(0, pagesInSavedChat), chat.processed)
		assert.Empty(t, chat.delayed)
	})
}

// 保存の失敗が長引いたあとの復旧の通知には、保存が成功した時刻から数えた失敗の時間を書く。
func TestChatLoopReportsFailureDurationOfSavingPageTokenOnRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		chat := newSavedChat(slices.Repeat([]saveOutcome{saveFails}, 30)...)

		chat.runFor(t, 2*time.Hour)

		var recovery []string
		for _, message := range chat.owner {
			if strings.Contains(message, "チャットの取得位置の保存が復旧しました") {
				recovery = append(recovery, message)
			}
		}
		if assert.Len(t, recovery, 1) {
			assert.NotContains(t, recovery[0], "1分未満")
			assert.Contains(t, recovery[0], "失敗していた時間は")
		}
	})
}

// 停止のときの、取得元の位置を戻す保存は、Firestore が応答しなくても期限（restorePositionTimeout）で打ち切って終わる。
func TestChatLoopStopsWithinTimeoutWhenRestoringPositionHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		chat := newSavedChat(slices.Repeat([]saveOutcome{saveFails}, 1000)...)
		hangingApp := &hangingRestoreChat{savedChat: chat}
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()
		// 保存に失敗して、ページを持っている間に停止の合図を送る。
		defer time.AfterFunc(10*time.Minute, stop).Stop()

		start := time.Now()
		newTestLoop(hangingApp).run(context.WithoutCancel(stopCtx), stopCtx)

		assert.True(t, hangingApp.restoreStarted, "取得元の位置を戻す保存を試みる")
		assert.Equal(t, time.Duration(0), time.Since(start)-10*time.Minute-restorePositionTimeout, "応答しない保存は、期限ちょうどで打ち切る")
	})
}

// hangingRestoreChat は、停止後の保存（取得元の位置を戻す保存）だけ、ctx が終わるまで応答しない chatApp。
type hangingRestoreChat struct {
	*savedChat
	restoreStarted bool
}

func (c *hangingRestoreChat) SaveLiveChatPosition(ctx context.Context, position repository.LiveChatPosition) error {
	if ctx.Err() == nil && c.saves >= 1 && position == (repository.LiveChatPosition{LiveChatID: "chat", PageToken: "0"}) {
		c.restoreStarted = true
		<-ctx.Done()
		return ctx.Err() //nolint:wrapcheck // テスト用の偽物
	}
	return c.savedChat.SaveLiveChatPosition(ctx, position)
}

// entriesDuringSaveFailure は、取得位置を保存できない間も AI の答えが届く chatApp。止めるときの順番を steps に残す。
type entriesDuringSaveFailure struct {
	savedChat
	steps []string
}

func (c *entriesDuringSaveFailure) SaveLiveChatPosition(ctx context.Context, position repository.LiveChatPosition) error {
	c.steps = append(c.steps, "save "+position.PageToken)
	return c.savedChat.SaveLiveChatPosition(ctx, position)
}

// FinishWaitingEntries は、本物と同じく、届いたまま残っている答えの入室も済ませる。
func (c *entriesDuringSaveFailure) FinishWaitingEntries(ctx context.Context) {
	c.steps = append(c.steps, "finish entries")
	for len(c.results) > 0 {
		c.EnterWithTimeResult(ctx, <-c.results)
	}
}

// 取得位置を保存できない間も、前のページで待たせた入室は済ませる。止めるときは、位置を戻してから残りの入室を済ませる
// （入室の処理が停止の期限までに終わらなくても、処理していないページは次の起動で処理できる）。
func TestChatLoopHandlesWaitingEntriesWhileSavingPageTokenFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		chat := &entriesDuringSaveFailure{savedChat: *newSavedChat(slices.Repeat([]saveOutcome{saveLosesReply}, 1000)...)}
		chat.results = make(chan workspaceapp.EntryTimeResult, 1)
		stopCtx, stop := context.WithCancel(t.Context())
		defer stop()
		time.AfterFunc(5*time.Minute, func() { chat.results <- workspaceapp.EntryTimeResult{} })
		time.AfterFunc(10*time.Minute, stop)

		newTestLoop(chat).run(context.WithoutCancel(stopCtx), stopCtx)

		assert.Equal(t, 1, chat.entered)
		assert.Empty(t, chat.processed)
		assert.Equal(t, []string{"save 1", "save 0", "finish entries"}, chat.steps[len(chat.steps)-3:])
		assert.Equal(t, "0", chat.position.PageToken)
	})
}

func (c *entriesDuringSaveFailure) EnterWithTimeResult(ctx context.Context, result workspaceapp.EntryTimeResult) {
	c.steps = append(c.steps, "enter")
	c.savedChat.EnterWithTimeResult(ctx, result)
}

// 停止の合図と AI の答えが同時に届いても、取得元の位置を戻してから入室を済ませる。
// 入室の処理が停止の期限までに終わらなくても、処理していないページを次の起動に残すため。
func TestChatLoopRestoresPositionBeforeEnteringWhenStopAndAnswerArriveTogether(t *testing.T) {
	for range 100 { // select は準備のできた case から1つを無作為に選ぶので、何度も試す
		synctest.Test(t, func(t *testing.T) {
			chat := &entriesDuringSaveFailure{savedChat: *newSavedChat(slices.Repeat([]saveOutcome{saveLosesReply}, 1000)...)}
			chat.results = make(chan workspaceapp.EntryTimeResult, 1)
			stopCtx, stop := context.WithCancel(t.Context())
			defer stop()
			// 保存の最中に両方を届けて、次の待ちで、停止の合図と答えの両方が受け取れる状態にする。
			chat.onSave = func() {
				if chat.saves == 1 {
					chat.results <- workspaceapp.EntryTimeResult{}
					stop()
				}
			}

			newTestLoop(chat).run(context.WithoutCancel(stopCtx), stopCtx)

			assert.Equal(t, 1, chat.entered)
			restored := slices.Index(chat.steps, "save 0")
			require.GreaterOrEqual(t, restored, 0, "取得元の位置を戻す")
			assert.Greater(t, slices.Index(chat.steps, "enter"), restored, "位置を戻してから入室する")
		})
	}
}
