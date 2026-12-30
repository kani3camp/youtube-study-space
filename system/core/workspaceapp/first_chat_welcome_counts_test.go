package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/core/youtubebot"
)

var (
	welcomeTargetViewer  = viewer{id: firstChatTargetUserA}
	welcomeHoldoutViewer = viewer{id: firstChatHoldoutUser}
)

// dayCounts は、日付ごとの項目の合計。
type dayCounts map[string]map[string]int

// registeringRepository は、利用者の登録と入室の時刻も覚える fakeSeatRepository。
type registeringRepository struct {
	*fakeSeatRepository
	createSeatErr error
}

func (r *registeringRepository) ReadUser(_ context.Context, _ *firestore.Transaction, userID string) (repository.UserDoc, error) {
	user, ok := r.users[userID]
	if !ok {
		return repository.UserDoc{}, fmt.Errorf("synthetic: %w", status.Error(codes.NotFound, ""))
	}
	return user, nil
}

func (r *registeringRepository) CreateUser(_ context.Context, _ *firestore.Transaction, userID string, user repository.UserDoc) error {
	r.users[userID] = user
	return nil
}

func (r *registeringRepository) UpdateUserLastEnteredDate(_ *firestore.Transaction, userID string, at time.Time) error {
	user := r.users[userID]
	user.LastEntered = at
	r.users[userID] = user
	return nil
}

func (r *registeringRepository) CreateSeat(tx *firestore.Transaction, seat repository.SeatDoc, isMember bool) error {
	if r.createSeatErr != nil {
		return r.createSeatErr
	}
	return r.fakeSeatRepository.CreateSeat(tx, seat, isMember)
}

func (r *registeringRepository) ReadSeatLimitsWHITEListWithSeatIDAndUserID(_ context.Context, seatID int, userID string, _ bool) ([]repository.SeatLimitDoc, error) {
	return []repository.SeatLimitDoc{{SeatID: seatID, UserID: userID, Until: time.Date(2100, time.January, 1, 0, 0, 0, 0, time.UTC)}}, nil
}

// conflictingDBClient は、どのトランザクションも、1回目の書き込みを捨ててもう1回試行する。
type conflictingDBClient struct {
	repository.DBClient
	repo *fakeSeatRepository
}

func (c *conflictingDBClient) RunTransaction(ctx context.Context, f func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
	users, general, member := maps.Clone(c.repo.users), maps.Clone(c.repo.seats[false]), maps.Clone(c.repo.seats[true])
	if err := f(ctx, &firestore.Transaction{}); err != nil {
		return err
	}
	c.repo.users, c.repo.seats[false], c.repo.seats[true] = users, general, member
	return f(ctx, &firestore.Transaction{})
}

// welcomeCountsBot は、初めての発言への案内の投稿の結果を選べる LiveChatBot。
type welcomeCountsBot struct {
	youtubebot.LiveChatBot
	posts       []string
	welcomeErr  error
	welcomeSkip bool // 配信が終わっていて、投稿せずに nil を返す
}

func (b *welcomeCountsBot) PostMessage(_ context.Context, message string) error {
	b.posts = append(b.posts, message)
	return nil
}

func (b *welcomeCountsBot) PostMessageOnce(ctx context.Context, _, message string) error {
	if b.welcomeErr != nil {
		return b.welcomeErr
	}
	if b.welcomeSkip {
		youtubebot.RecordPostSkipped(ctx)
		return nil
	}
	return b.PostMessage(ctx, message)
}

// welcomeCountsHarness は、発言から件数の書き込みまでを、偽の席・利用者・時計で通して確かめる。
type welcomeCountsHarness struct {
	*entryTimeHarness
	users *registeringRepository
	bot   *welcomeCountsBot
	now   time.Time

	mu     sync.Mutex
	writes []map[string][]string
	// write は、書き込みの結果。nil なら成功する。
	write func(ctx context.Context) error
}

func runWelcomeCountsTest(t *testing.T, f func(t *testing.T, h *welcomeCountsHarness)) {
	t.Helper()
	runEntryTimeTest(t, func(t *testing.T, base *entryTimeHarness) {
		h := &welcomeCountsHarness{
			entryTimeHarness: base,
			users:            &registeringRepository{fakeSeatRepository: base.repo},
			bot:              &welcomeCountsBot{},
			now:              time.Date(2026, time.December, 20, 10, 0, 0, 0, timeutil.JapanLocation()),
		}
		h.app.Repository, h.app.LiveChatBot = h.users, h.bot
		h.app.nowFunc = func() time.Time { return h.now }
		h.app.addFirstChatWelcomeCounts = func(ctx context.Context, itemsByDay map[string][]string) error {
			h.mu.Lock()
			h.writes = append(h.writes, itemsByDay)
			h.mu.Unlock()
			if h.write != nil {
				return h.write(ctx)
			}
			return nil
		}
		f(t, h)
	})
}

func (h *welcomeCountsHarness) say(t *testing.T, v viewer, message string) {
	t.Helper()
	ctx := WithSourceLiveChatID(t.Context(), firstChatLiveChatID)
	require.NoError(t, h.app.ProcessMessage(ctx, h.ngWords, message, v.id, v.id+"さま", "", v.isModerator, v.isOwner, v.member))
}

// takeCounts は、前に呼んだ後に書き込まれた件数の合計を返す。
func (h *welcomeCountsHarness) takeCounts() dayCounts {
	synctest.Wait()
	h.mu.Lock()
	defer h.mu.Unlock()
	totals := dayCounts{}
	for _, write := range h.writes {
		for day, items := range write {
			if totals[day] == nil {
				totals[day] = map[string]int{}
			}
			for _, item := range items {
				totals[day][item]++
			}
		}
	}
	h.writes = nil
	return totals
}

func TestFirstChatWelcomeCounts_FirstMessage(t *testing.T) {
	const day = "2026-12-20"
	targetOnly := dayCounts{day: {"welcome-target": 1}}
	tests := []struct {
		name    string
		viewer  viewer
		message string
		setup   func(h *welcomeCountsHarness)
		want    dayCounts
	}{
		{name: "出す組", viewer: welcomeTargetViewer, want: dayCounts{day: {"welcome-target": 1, "welcome-posted": 1}}},
		{name: "出さない組", viewer: welcomeHoldoutViewer, want: dayCounts{day: {"welcome-holdout": 1}}},
		{
			name: "投稿の失敗", viewer: welcomeTargetViewer, want: targetOnly,
			setup: func(h *welcomeCountsHarness) { h.bot.welcomeErr = errors.New("synthetic post failure") },
		},
		{
			name: "配信の終了で投稿しなかった", viewer: welcomeTargetViewer, want: targetOnly,
			setup: func(h *welcomeCountsHarness) { h.bot.welcomeSkip = true },
		},
		{
			name: "頻度の制限で出さなかった", viewer: welcomeTargetViewer, want: targetOnly,
			setup: func(h *welcomeCountsHarness) { h.app.firstChatWelcomes.TryAcquire("other", h.now) },
		},
		{name: "モデレーター", viewer: viewer{id: firstChatTargetUserA, isModerator: true}, want: dayCounts{}},
		{name: "配信のオーナー", viewer: viewer{id: firstChatHoldoutUser, isOwner: true}, want: dayCounts{}},
		{name: "書き間違いの案内の対象", viewer: welcomeTargetViewer, message: "in 117", want: dayCounts{}},
		{name: "コマンド", viewer: welcomeTargetViewer, message: "!hello", want: dayCounts{}},
		{name: "登録済みの人", viewer: viewerA, want: dayCounts{}},
		{
			name: "登録の再試行", viewer: welcomeTargetViewer, want: dayCounts{day: {"welcome-target": 1, "welcome-posted": 1}},
			setup: func(h *welcomeCountsHarness) { h.repo.db = &conflictingDBClient{repo: h.repo} },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runWelcomeCountsTest(t, func(t *testing.T, h *welcomeCountsHarness) {
				if tt.setup != nil {
					tt.setup(h)
				}
				message := tt.message
				if message == "" {
					message = "こんにちは"
				}
				h.say(t, tt.viewer, message)
				assert.Equal(t, tt.want, h.takeCounts())

				h.say(t, tt.viewer, "またこんにちは")
				assert.Empty(t, h.takeCounts(), "2回目の発言")
			})
		})
	}
}

// 登録から24時間以内の初めての入室は登録した日に、初めての入室の合計は入室した日に足す。
func TestFirstChatWelcomeCounts_FirstEntryAfterRegistration(t *testing.T) {
	registeredAt := time.Date(2026, time.December, 20, 23, 50, 0, 0, timeutil.JapanLocation())
	tests := []struct {
		name   string
		viewer viewer
		after  time.Duration
		want   dayCounts
	}{
		{"出す組が同じ日に入室", welcomeTargetViewer, time.Minute, dayCounts{"2026-12-20": {"welcome-target-entered": 1, "first-entries": 1}}},
		{"出さない組が同じ日に入室", welcomeHoldoutViewer, time.Minute, dayCounts{"2026-12-20": {"welcome-holdout-entered": 1, "first-entries": 1}}},
		{"日付をまたいで入室", welcomeTargetViewer, time.Hour, dayCounts{"2026-12-20": {"welcome-target-entered": 1}, "2026-12-21": {"first-entries": 1}}},
		{"24時間ちょうど", welcomeHoldoutViewer, 24 * time.Hour, dayCounts{"2026-12-20": {"welcome-holdout-entered": 1}, "2026-12-21": {"first-entries": 1}}},
		{"24時間を過ぎた", welcomeTargetViewer, 24*time.Hour + time.Microsecond, dayCounts{"2026-12-21": {"first-entries": 1}}},
		{"モデレーター", viewer{id: firstChatTargetUserA, isModerator: true}, time.Minute, dayCounts{"2026-12-20": {"first-entries": 1}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runWelcomeCountsTest(t, func(t *testing.T, h *welcomeCountsHarness) {
				h.now = registeredAt
				h.say(t, tt.viewer, "こんにちは")
				h.takeCounts()

				h.now = registeredAt.Add(tt.after)
				h.say(t, tt.viewer, "!in 数学")
				assert.Equal(t, tt.want, h.takeCounts())
			})
		})
	}
}

func TestFirstChatWelcomeCounts_OnlyTheFirstEntryCounts(t *testing.T) {
	runWelcomeCountsTest(t, func(t *testing.T, h *welcomeCountsHarness) {
		h.say(t, welcomeTargetViewer, "こんにちは")
		h.now = h.now.Add(time.Minute)
		h.say(t, welcomeTargetViewer, "!1")
		h.takeCounts()

		for _, message := range []string{"!in", "!in 数学", "!2", "!out", "!in"} {
			h.now = h.now.Add(time.Minute)
			h.say(t, welcomeTargetViewer, message)
			assert.Empty(t, h.takeCounts(), message)
		}
		assert.Len(t, h.entries(), 3, "入室・席の移動・入り直し")
	})
}

// 登録した発言での入室は、合計にだけ数える。
func TestFirstChatWelcomeCounts_EntryByRegisteringMessage(t *testing.T) {
	totalOnly := dayCounts{"2026-12-20": {"first-entries": 1}}
	t.Run("すぐに入室", func(t *testing.T) {
		runWelcomeCountsTest(t, func(t *testing.T, h *welcomeCountsHarness) {
			h.say(t, welcomeTargetViewer, "!in 数学")
			assert.Equal(t, totalOnly, h.takeCounts())
		})
	})

	// 答えを待った入室は、本人や別の人の次の発言の処理中にも、発言のない間にも済む。どの場面でも、入室を頼んだ発言で判断する。
	finishes := map[string]func(t *testing.T, h *welcomeCountsHarness){
		"答えが届いた": func(t *testing.T, h *welcomeCountsHarness) {
			t.Helper()
			h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
			h.receiveResult(t)
		},
		"登録済みの別の人の発言": func(t *testing.T, h *welcomeCountsHarness) {
			t.Helper()
			h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
			synctest.Wait()
			h.say(t, viewerB, "こんにちは")
		},
		"別の人の登録した発言": func(t *testing.T, h *welcomeCountsHarness) {
			t.Helper()
			h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
			synctest.Wait()
			h.say(t, viewer{id: firstChatTargetUserB}, "!hello")
		},
		"本人の次のコマンド": func(t *testing.T, h *welcomeCountsHarness) {
			t.Helper()
			h.say(t, welcomeTargetViewer, "!in")
		},
		"停止の前": func(t *testing.T, h *welcomeCountsHarness) {
			t.Helper()
			h.app.FinishWaitingEntries(t.Context())
		},
	}
	for name, finish := range finishes {
		t.Run("登録した発言の入室が待ってから済む/"+name, func(t *testing.T) {
			runWelcomeCountsTest(t, func(t *testing.T, h *welcomeCountsHarness) {
				h.say(t, welcomeTargetViewer, "!in 漢検 35分")
				require.Empty(t, h.entries())
				require.Empty(t, h.takeCounts(), "待っている間は数えない")
				finish(t, h)
				require.Len(t, h.entries(), 1)
				assert.Equal(t, totalOnly, h.takeCounts())
			})
		})
		t.Run("別の発言の入室が待ってから済む/"+name, func(t *testing.T) {
			runWelcomeCountsTest(t, func(t *testing.T, h *welcomeCountsHarness) {
				h.say(t, welcomeTargetViewer, "こんにちは")
				h.say(t, welcomeTargetViewer, "!in 漢検 35分")
				require.Empty(t, h.entries())
				h.takeCounts()
				finish(t, h)
				require.Len(t, h.entries(), 1)
				assert.Equal(t, dayCounts{"2026-12-20": {"welcome-target-entered": 1, "first-entries": 1}}, h.takeCounts())
			})
		})
	}
}

func TestFirstChatWelcomeCounts_FollowsTheEntryTransaction(t *testing.T) {
	t.Run("失敗した入室は数えない", func(t *testing.T) {
		runWelcomeCountsTest(t, func(t *testing.T, h *welcomeCountsHarness) {
			h.say(t, welcomeTargetViewer, "こんにちは")
			h.takeCounts()
			h.users.createSeatErr = errors.New("synthetic write failure")
			require.Error(t, h.process(t, welcomeTargetViewer, "!in"))
			assert.Empty(t, h.takeCounts())
		})
	})
	t.Run("コミットの失敗は数えない", func(t *testing.T) {
		runWelcomeCountsTest(t, func(t *testing.T, h *welcomeCountsHarness) {
			h.say(t, welcomeTargetViewer, "こんにちは")
			h.takeCounts()
			h.app.SetProcessedUser(welcomeTargetViewer.id, "", "", false, false, false)
			h.repo.db = &commitFailingDBClient{}
			require.ErrorIs(t, h.app.In(t.Context(), enterSeatOne(false, "")), errSyntheticCommit)
			assert.Empty(t, h.takeCounts())
		})
	})
	t.Run("再試行した入室は1回だけ数える", func(t *testing.T) {
		runWelcomeCountsTest(t, func(t *testing.T, h *welcomeCountsHarness) {
			h.repo.db = &conflictingDBClient{repo: h.repo}
			h.say(t, welcomeTargetViewer, "こんにちは")
			h.takeCounts()
			h.say(t, welcomeTargetViewer, "!in")
			assert.Equal(t, dayCounts{"2026-12-20": {"welcome-target-entered": 1, "first-entries": 1}}, h.takeCounts())
		})
	})
}

var errSyntheticCommit = errors.New("synthetic commit failure")

// commitFailingDBClient は、処理は成功するが、コミットで失敗する。
type commitFailingDBClient struct{ repository.DBClient }

func (*commitFailingDBClient) RunTransaction(ctx context.Context, f func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
	if err := f(ctx, &firestore.Transaction{}); err != nil {
		return err
	}
	return errSyntheticCommit
}

func TestFirstChatWelcomeCounts_StopsAfterMarchFirst(t *testing.T) {
	end := time.Date(2027, time.March, 2, 0, 0, 0, 0, timeutil.JapanLocation())
	runWelcomeCountsTest(t, func(t *testing.T, h *welcomeCountsHarness) {
		h.now = end.Add(-time.Nanosecond)
		h.say(t, welcomeTargetViewer, "こんにちは")
		assert.Equal(t, dayCounts{"2027-03-01": {"welcome-target": 1, "welcome-posted": 1}}, h.takeCounts())

		h.now = end
		h.say(t, welcomeTargetViewer, "!in")
		h.say(t, welcomeHoldoutViewer, "こんにちは")
		assert.Empty(t, h.takeCounts())
		assert.Len(t, h.entries(), 1, "記録が止まっても入室できる")
	})
}

// 書き込みが失敗しても応答しなくても、返信と入室は変わらず、待たない。1回だけ試し、ログには失敗の種類だけを出す。
func TestFirstChatWelcomeCounts_WriteFailureDoesNotAffectChat(t *testing.T) {
	run := func(t *testing.T, write func(ctx context.Context) error, check func(t *testing.T, h *welcomeCountsHarness)) (posts []string, entries []entry) {
		t.Helper()
		runWelcomeCountsTest(t, func(t *testing.T, h *welcomeCountsHarness) {
			h.write = write
			start := time.Now()
			h.say(t, welcomeTargetViewer, "こんにちは")
			h.say(t, welcomeTargetViewer, "!1 数学")
			assert.Zero(t, time.Since(start), "書き込みを待たない")
			posts, entries = h.bot.posts, h.entries()

			time.Sleep(time.Minute)
			synctest.Wait()
			assert.Len(t, h.writes, 2, "発言と入室で1回ずつ。試し直さない")
			assert.Empty(t, h.toOwner.messages)
			check(t, h)
		})
		return posts, entries
	}
	wantPosts, wantEntries := run(t, nil, func(t *testing.T, h *welcomeCountsHarness) {
		t.Helper()
		assert.NotContains(t, h.logs.String(), "first chat welcome counts")
	})
	require.Len(t, wantPosts, 2)
	require.Len(t, wantEntries, 1)

	for name, write := range map[string]func(ctx context.Context) error{
		"失敗": func(context.Context) error {
			return status.Error(codes.Unavailable, "synthetic "+firstChatTargetUserA+"さま")
		},
		"応答なし": func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		},
	} {
		t.Run(name, func(t *testing.T) {
			posts, entries := run(t, write, func(t *testing.T, h *welcomeCountsHarness) {
				t.Helper()
				var lines []string
				for line := range strings.Lines(h.logs.String()) {
					if strings.Contains(line, "first chat welcome counts") {
						lines = append(lines, line)
					}
				}
				require.Len(t, lines, 2)
				for _, line := range lines {
					assert.Contains(t, line, `"error_class":"first_chat_welcome_counts_failed"`)
					for _, private := range []string{firstChatTargetUserA, "さま", "数学", "こんにちは", "welcome-target", "2026-12-20"} {
						assert.NotContains(t, line, private)
					}
				}
			})
			assert.Equal(t, wantPosts, posts)
			assert.Equal(t, wantEntries, entries)
		})
	}
}

// 起動した Bot は、件数を config の1つの文書へ、日付と項目名だけで書く。
func TestFirstChatWelcomeCounts_WritesOnlyDaysAndItems(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	fake := startReadRecordingFirestore(t)
	app, err := NewWorkspaceAppForProject(t.Context(), "test-project", option.WithoutAuthentication())
	require.NoError(t, err)
	defer app.CloseFirestoreClient()
	app.LiveChatBot = &welcomeCountsBot{}
	app.nowFunc = func() time.Time { return time.Date(2026, time.December, 20, 10, 0, 0, 0, timeutil.JapanLocation()) }
	app.SetProcessedUser(firstChatTargetUserA, "テストユーザー", "", false, false, false)

	app.replyFirstChatWelcome(WithSourceLiveChatID(t.Context(), firstChatLiveChatID), app.currentTime())

	select {
	case commit := <-fake.commits:
		require.Len(t, commit.GetWrites(), 1)
		write := commit.GetWrites()[0]
		assert.Equal(t, "config/first-chat-welcome-counts", strings.SplitAfter(write.GetUpdate().GetName(), "/documents/")[1])
		assert.Empty(t, write.GetUpdate().GetFields())
		var fields []string
		for _, transform := range write.GetUpdateTransforms() {
			assert.Equal(t, int64(1), transform.GetIncrement().GetIntegerValue())
			fields = append(fields, transform.GetFieldPath())
		}
		assert.ElementsMatch(t, []string{"days.`2026-12-20`.`welcome-target`", "days.`2026-12-20`.`welcome-posted`"}, fields)
	case <-time.After(10 * time.Second):
		t.Fatal("件数を書き込んでいない")
	}
}
