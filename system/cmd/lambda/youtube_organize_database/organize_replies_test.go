package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/api/option"
	"google.golang.org/api/youtube/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	"app.modules/core/repository"
	mockrepository "app.modules/core/repository/mocks"
	"app.modules/core/workspaceapp"
	"app.modules/core/youtubebot"
)

// lambdaTimeout は、CDK で設定している youtube_organize_database の上限。
const lambdaTimeout = 50 * time.Second

type seatKey struct {
	isMember bool
	id       int
}

// organizeWorld は、Lambda の実行をまたいで残るもの（Firestore と YouTube のチャット）。
type organizeWorld struct {
	t        *testing.T
	seats    map[seatKey]repository.SeatDoc
	segments map[string]int // 確定した作業区間の数（セッションごと）
	workSec  map[string]int // 確定した累計の作業時間（利用者ごと）
	posts    []string       // YouTube が受け取った投稿
	postsMu  sync.Mutex     // 応答しない投稿では、受け取る側と実行する側の間に順序が付かないため、posts を守る

	// 以下は失敗のさせ方。番号はどれも、実行をまたいだ通し番号で1から。
	commit   func(ctx context.Context, attempt int) error // 席の書き込みの後、確定の直前に呼ぶ。エラーなら書き込みを取り消す
	listing  func(isMember bool) error                    // 自動退室の候補の読み取り
	respond  func(post int, w http.ResponseWriter, r *http.Request)
	authHang bool // 認証の更新が止まり、呼び出し元の期限を無視して30秒待つ

	commits int
}

const (
	memberExit   = "@メンバー退室 さんが退室しました🚪 （+ 60分、VIP1番席）"
	memberResume = "@メンバー再開 さんが作業を再開します🔥（VIP2番席、自動退室まで60分）"
	normalExit   = "@一般退室 さんが退室しました🚪 （+ 60分、1番席）"
	normalResume = "@一般再開 さんが作業を再開します🔥（2番席、自動退室まで60分）"
)

// privateWorkName は、席に入れておく作業名の目印。
const privateWorkName = "の作業名の目印"

// minuteLater は、1分後の実行で確定したときの案内を返す。
func minuteLater(reply string) string {
	return strings.NewReplacer("+ 60分", "+ 61分", "まで60分", "まで59分").Replace(reply)
}

var allReplies = []string{memberExit, memberResume, normalExit, normalResume}

// newOrganizeWorld は、両方のルームに、自動退室する席（1番）と、休憩から作業に戻る席（2番）を1つずつ置く。
func newOrganizeWorld(t *testing.T) *organizeWorld {
	t.Helper()
	world := &organizeWorld{
		t: t, seats: map[seatKey]repository.SeatDoc{}, segments: map[string]int{}, workSec: map[string]int{},
		commit:  func(context.Context, int) error { return nil },
		listing: func(bool) error { return nil },
		respond: func(_ int, w http.ResponseWriter, _ *http.Request) {
			assert.NoError(t, json.NewEncoder(w).Encode(youtube.LiveChatMessage{}))
		},
	}
	now := time.Now()
	enteredAt := now.Add(-time.Hour)
	expired := now.Add(-time.Second)
	for isMember, room := range map[bool]string{true: "メンバー", false: "一般"} {
		world.seats[seatKey{isMember, 1}] = repository.SeatDoc{
			SeatID: 1, UserID: room + "退室", SessionID: room + "退室", UserDisplayName: room + "退室", WorkName: room + privateWorkName, State: repository.WorkState,
			EnteredAt: enteredAt, CurrentStateStartedAt: enteredAt, CurrentSegmentStartedAt: enteredAt, CurrentStateUntil: expired, Until: expired,
		}
		world.seats[seatKey{isMember, 2}] = repository.SeatDoc{
			SeatID: 2, UserID: room + "再開", SessionID: room + "再開", UserDisplayName: room + "再開", WorkName: room + privateWorkName, State: repository.BreakState,
			EnteredAt: enteredAt, CurrentStateStartedAt: enteredAt, CurrentSegmentStartedAt: enteredAt, CurrentStateUntil: expired, Until: now.Add(time.Hour + 30*time.Second),
		}
	}
	return world
}

func (w *organizeWorld) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/youtube/v3/liveBroadcasts" { // 投稿に続けて失敗したときの、配信の確かめ直し
		rw.WriteHeader(http.StatusInternalServerError)
		return
	}
	if !assert.Equal(w.t, "POST /youtube/v3/liveChat/messages", r.Method+" "+r.URL.Path) {
		return
	}
	var message youtube.LiveChatMessage
	assert.NoError(w.t, json.NewDecoder(r.Body).Decode(&message))
	w.postsMu.Lock()
	w.posts = append(w.posts, message.Snippet.TextMessageDetails.MessageText)
	post := len(w.posts)
	w.postsMu.Unlock()
	rw.Header().Set("Content-Type", "application/json")
	w.respond(post, rw, r)
}

// receivedPosts は、YouTube がこれまでに受け取った投稿を返す。
func (w *organizeWorld) receivedPosts() []string {
	w.postsMu.Lock()
	defer w.postsMu.Unlock()
	return append([]string(nil), w.posts...)
}

func hang(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }

// expiredSeats は、期限に達した席を席番号の順に返す。
func (w *organizeWorld) expiredSeats(isMember bool, isExpired func(repository.SeatDoc) bool) []repository.SeatDoc {
	var expired []repository.SeatDoc
	for id := 1; id <= 2; id++ {
		if seat, ok := w.seats[seatKey{isMember, id}]; ok && isExpired(seat) {
			expired = append(expired, seat)
		}
	}
	return expired
}

// repository は、トランザクションの書き込みを確定したときだけ world に残す Repository を返す。
func (w *organizeWorld) repository() repository.Repository {
	ctrl := gomock.NewController(w.t)
	store, db := mockrepository.NewMockRepository(ctrl), mockrepository.NewMockDBClient(ctrl)
	store.EXPECT().FirestoreClient().Return(db).AnyTimes()
	db.EXPECT().Close().Return(nil).AnyTimes()
	db.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
			if ctx.Err() != nil {
				return status.FromContextError(ctx.Err()).Err()
			}
			seats, segments, workSec := maps.Clone(w.seats), maps.Clone(w.segments), maps.Clone(w.workSec)
			err := f(ctx, &firestore.Transaction{})
			if err == nil {
				w.commits++
				err = w.commit(ctx, w.commits)
			}
			if err != nil {
				w.seats, w.segments, w.workSec = seats, segments, workSec
			}
			return err
		}).AnyTimes()
	store.EXPECT().ReadSeatsExpiredUntil(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, now time.Time, isMember bool) ([]repository.SeatDoc, error) {
			return w.expiredSeats(isMember, func(seat repository.SeatDoc) bool { return seat.Until.Before(now) }), w.listing(isMember)
		}).AnyTimes()
	store.EXPECT().ReadSeatsExpiredBreakUntil(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, now time.Time, isMember bool) ([]repository.SeatDoc, error) {
			return w.expiredSeats(isMember, func(seat repository.SeatDoc) bool {
				return seat.State == repository.BreakState && seat.CurrentStateUntil.Before(now)
			}), nil
		}).AnyTimes()
	store.EXPECT().ReadSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ *firestore.Transaction, id int, isMember bool) (repository.SeatDoc, error) {
			seat, ok := w.seats[seatKey{isMember, id}]
			if !ok {
				return seat, status.Error(codes.NotFound, "no seat")
			}
			return seat, nil
		}).AnyTimes()
	store.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ *firestore.Transaction, seat repository.SeatDoc, isMember bool) error {
			w.seats[seatKey{isMember, seat.SeatID}] = seat
			return nil
		}).AnyTimes()
	store.EXPECT().DeleteSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ *firestore.Transaction, id int, isMember bool) error {
			delete(w.seats, seatKey{isMember, id})
			return nil
		}).AnyTimes()
	store.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ *firestore.Transaction, segment repository.WorkSegmentDoc) error {
			w.segments[segment.SessionID]++
			return nil
		}).AnyTimes()
	store.EXPECT().ReadUser(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ *firestore.Transaction, userID string) (repository.UserDoc, error) {
			return repository.UserDoc{TotalStudySec: w.workSec[userID]}, nil
		}).AnyTimes()
	store.EXPECT().UpdateUserTotalTime(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ *firestore.Transaction, userID string, totalSec, _ int) error {
			w.workSec[userID] = totalSec
			return nil
		}).AnyTimes()
	store.EXPECT().ReadWorkStateSegmentsBySessionID(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	store.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	store.EXPECT().UpdateUserLastExitedDate(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	store.EXPECT().ReadLiveChatPosition(gomock.Any()).Return(repository.LiveChatPosition{LiveChatID: "live-chat-id"}, nil).AnyTimes()
	return store
}

// organizeApp は、期限切れの着席制限の掃除と、オーナーへの直接の通知だけを省いた、本物の WorkspaceApp。
type organizeApp struct{ *workspaceapp.WorkspaceApp }

func (organizeApp) OrganizeDBDeleteExpiredSeatLimits(context.Context, bool) error { return nil }

func (organizeApp) MessageToOwnerWithError(context.Context, string, error) {}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// organizeRun は、1回の実行の結果。
type organizeRun struct {
	posts   []string // この実行で YouTube が受け取った投稿
	elapsed time.Duration
	logs    string // ERROR ログ
	allLogs string // 全レベルのログ
}

// run は、Lambda を1回実行する。WorkspaceApp は本番と同じく毎回作り直す。
func (w *organizeWorld) run() organizeRun {
	w.t.Helper()
	server := httptest.NewTestServer(w.t, w)
	client := server.Client() // URL は最初の Client で決まる
	if w.authHang {
		client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			time.Sleep(30 * time.Second)
			return nil, errors.New("synthetic token refresh timeout")
		})}
	}
	service, err := youtube.NewService(w.t.Context(), option.WithEndpoint(server.URL+"/"), option.WithHTTPClient(client), option.WithoutAuthentication())
	require.NoError(w.t, err)
	store := w.repository()
	app := &workspaceapp.WorkspaceApp{
		Configs: &workspaceapp.Configs{}, Repository: store,
		LiveChatBot: &youtubebot.YoutubeLiveChatBot{LiveChatID: "live-chat-id", BotYoutubeService: service, ChannelYoutubeService: service, FirestoreController: store},
	}
	defer stubOrganizeDatabaseDeps(w.t, organizeApp{app}, nil, nil)()
	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previousLogger)

	ctx, cancel := context.WithTimeout(w.t.Context(), lambdaTimeout)
	defer cancel()
	started, postsBefore := time.Now(), len(w.receivedPosts())
	response, err := OrganizeDatabase(ctx)
	require.NoError(w.t, err)
	assert.Equal(w.t, okResponse(), response)
	return organizeRun{
		posts: append([]string(nil), w.receivedPosts()[postsBefore:]...), elapsed: time.Since(started),
		logs: errorLogLines(w.t, logs.String()), allLogs: logs.String(),
	}
}

// errorLogLines は、ERROR ログの行だけを返す。
func errorLogLines(t *testing.T, logs string) string {
	t.Helper()
	var lines strings.Builder
	for line := range strings.Lines(logs) {
		var entry struct {
			Level string `json:"level"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &entry))
		if entry.Level == slog.LevelError.String() {
			lines.WriteString(line)
		}
	}
	return lines.String()
}

// requireOrganizedOnce は、全員の退室・再開が1回ずつ記録されていることを確かめる。
func (w *organizeWorld) requireOrganizedOnce() {
	w.t.Helper()
	assert.Equal(w.t, map[string]int{"メンバー退室": 1, "メンバー再開": 1, "一般退室": 1, "一般再開": 1}, w.segments, "作業区間")
	assert.Len(w.t, w.workSec, 2, "退室した人だけに作業時間を足す")
	require.Len(w.t, w.seats, 2, "退室した席が残っている")
	for _, isMember := range []bool{true, false} {
		assert.Equal(w.t, repository.WorkState, w.seats[seatKey{isMember, 2}].State)
	}
}

// 毎分の整理は、途中で何が失敗しても、確定した席の案内だけを、確定した順に投稿し、届いた案内を繰り返さない。
// 案内の投稿が失敗しても席の記録は変わらず、確定できなかった席は次の回で片づく。
func TestOrganizeDatabaseKeepsRecordsAndRepliesConsistentOnFailure(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	waitForTimeout := func(ctx context.Context) error {
		<-ctx.Done()
		return status.FromContextError(ctx.Err()).Err()
	}
	for _, tt := range []struct {
		name  string
		setUp func(world *organizeWorld)
		// 1回目の実行で受け取る投稿と、終わった後に確定している席の数、所要時間。
		wantPosts   []string
		wantCommits int
		wantElapsed time.Duration
		wantErrors  []string // ERROR ログの error_class
		wantSkipped string   // 投稿しなかった案内の数のログ
		// 次の分の実行で受け取る投稿。
		wantNextPosts []string
	}{
		{name: "成功", setUp: func(*organizeWorld) {}, wantPosts: allReplies, wantCommits: 4},
		{
			name: "席の1件の確定が失敗",
			setUp: func(world *organizeWorld) {
				world.commit = func(_ context.Context, attempt int) error {
					if attempt == 1 {
						return status.Error(codes.Unavailable, "synthetic commit failure")
					}
					return nil
				}
			},
			wantPosts: []string{memberResume, normalExit, normalResume}, wantCommits: 3,
			wantErrors:    []string{"seat_organize_failed"},
			wantNextPosts: []string{minuteLater(memberExit)},
		},
		{
			name: "途中の席で時間切れ",
			setUp: func(world *organizeWorld) {
				world.commit = func(ctx context.Context, attempt int) error {
					if attempt == 2 {
						return waitForTimeout(ctx)
					}
					return nil
				}
			},
			wantCommits: 1, wantElapsed: 45 * time.Second,
			wantErrors: []string{"deadline_exceeded", "organize_replies_skipped"}, wantSkipped: `"skipped_count":1`,
			wantNextPosts: []string{
				minuteLater(memberResume), minuteLater(normalExit),
				minuteLater(normalResume),
			},
		},
		{
			name: "メンバー席は成功し、一般席の読み取りが失敗",
			setUp: func(world *organizeWorld) {
				failed := false
				world.listing = func(isMember bool) error {
					if isMember || failed {
						return nil
					}
					failed = true
					return status.Error(codes.Unavailable, "synthetic read failure")
				}
			},
			wantPosts: []string{memberExit, memberResume}, wantCommits: 2,
			wantErrors: []string{"organize_failed"},
			wantNextPosts: []string{
				minuteLater(normalExit), minuteLater(normalResume),
			},
		},
		{
			name: "案内の1件目で応答がない",
			setUp: func(world *organizeWorld) {
				world.respond = func(_ int, w http.ResponseWriter, r *http.Request) { hang(w, r) }
			},
			wantPosts: allReplies[:1], wantCommits: 4, wantElapsed: 5 * time.Second,
			wantErrors: []string{"reply_failed", "organize_replies_skipped"}, wantSkipped: `"skipped_count":3`,
		},
		{
			name: "案内の途中で応答がない",
			setUp: func(world *organizeWorld) {
				succeed := world.respond
				world.respond = func(post int, w http.ResponseWriter, r *http.Request) {
					if post == 3 {
						hang(w, r)
						return
					}
					succeed(post, w, r)
				}
			},
			wantPosts: allReplies[:3], wantCommits: 4, wantElapsed: 5 * time.Second,
			wantErrors: []string{"reply_failed", "organize_replies_skipped"}, wantSkipped: `"skipped_count":1`,
		},
		{
			name: "案内の1件目だけがエラー応答で失敗",
			setUp: func(world *organizeWorld) {
				succeed := world.respond
				world.respond = func(post int, w http.ResponseWriter, r *http.Request) {
					if post <= 2 { // 最初の試行と再試行
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					succeed(post, w, r)
				}
			},
			wantPosts: append([]string{memberExit}, allReplies...), wantCommits: 4,
			wantErrors: []string{"reply_failed"},
		},
		{
			name:        "認証の更新が止まり、案内の期限より長くかかる",
			setUp:       func(world *organizeWorld) { world.authHang = true },
			wantCommits: 4, wantElapsed: 30 * time.Second,
			wantErrors: []string{"reply_failed", "organize_replies_skipped"}, wantSkipped: `"skipped_count":3`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				world := newOrganizeWorld(t)
				tt.setUp(world)
				started := time.Now()

				first := world.run()

				assert.Equal(t, tt.wantPosts, first.posts)
				assert.Len(t, world.segments, tt.wantCommits, "確定した席")
				assert.Equal(t, tt.wantElapsed, first.elapsed)
				assert.Equal(t, tt.wantErrors, errorClasses(t, first.logs))
				assert.Contains(t, first.logs, tt.wantSkipped)
				for _, private := range []string{"メンバー退室", "メンバー再開", "一般退室", "一般再開"} {
					assert.NotContains(t, first.logs, private, "ERROR ログに表示名を書かない")
				}

				// 次の分の実行。YouTube も Firestore も直っている。
				time.Sleep(time.Minute - time.Since(started))
				world.authHang = false
				second := world.run()

				assert.Equal(t, tt.wantNextPosts, second.posts)
				world.requireOrganizedOnce()
			})
		})
	}
}

func errorClasses(t *testing.T, logs string) []string {
	t.Helper()
	var classes []string
	for line := range strings.Lines(logs) {
		var entry struct {
			ErrorClass string `json:"error_class"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &entry))
		classes = append(classes, entry.ErrorClass)
	}
	return classes
}

// 同じ分にもう一度起動しても、確定済みの席を二重に記録せず、案内も二重に投稿しない。
func TestOrganizeDatabaseRunTwiceInSameMinuteDoesNotRepeat(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	synctest.Test(t, func(t *testing.T) {
		world := newOrganizeWorld(t)

		assert.Equal(t, allReplies, world.run().posts)
		assert.Empty(t, world.run().posts)

		world.requireOrganizedOnce()
	})
}

// 自動退室・作業再開の案内は、どう終わっても、返信の種類・文字数・結果だけがログに残る。
// 表示名・作業名・返信の文と、それらを含む YouTube や Firestore のエラー文は、どのレベルのログにも出ない。
func TestOrganizeDatabaseLogsRepliesWithoutTheirText(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	replyError := func(w http.ResponseWriter, code int, reason, reply string) {
		w.WriteHeader(code)
		detail := reply + " メンバー" + privateWorkName
		assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
			"code": code, "message": detail, "errors": []map[string]any{{"reason": reason, "message": detail}},
		}}))
	}
	const (
		posting = "posting a live chat reply"
		posted  = "live chat reply posted"
		skipped = "live chat reply skipped because live chat ended"
		failed  = "live chat reply failed"
	)
	type replyLog struct {
		Msg         string `json:"msg"`
		ReplyKind   string `json:"reply_kind"`
		ReplyLength int    `json:"reply_length"`
		ErrorKind   string `json:"error_kind"`
		ErrorCode   string `json:"error_code"`
	}
	// repliesLogs は、案内1件ごとの、投稿の前と結果のログを返す。
	repliesLogs := func(replies []string, result, errorKind, errorCode string) []replyLog {
		var logs []replyLog
		for i, reply := range replies {
			kind, length := []string{"自動退室", "作業再開"}[i%2], utf8.RuneCountInString(reply)
			logs = append(logs, replyLog{posting, kind, length, "", ""}, replyLog{result, kind, length, errorKind, errorCode})
		}
		return logs
	}
	for _, tt := range []struct {
		name  string
		setUp func(world *organizeWorld)
		want  []replyLog
	}{
		{name: "成功", setUp: func(*organizeWorld) {}, want: repliesLogs(allReplies, posted, "", "")},
		{
			name: "投稿の失敗",
			setUp: func(world *organizeWorld) {
				world.respond = func(post int, w http.ResponseWriter, _ *http.Request) {
					replyError(w, http.StatusForbidden, "quotaExceeded", world.receivedPosts()[post-1])
				}
			},
			want: repliesLogs(allReplies, failed, "http", "quotaExceeded"),
		},
		{
			name: "再試行しても失敗",
			setUp: func(world *organizeWorld) {
				world.respond = func(post int, w http.ResponseWriter, _ *http.Request) {
					replyError(w, http.StatusInternalServerError, "backendError", world.receivedPosts()[post-1])
				}
			},
			want: repliesLogs(allReplies, failed, "http", ""),
		},
		{
			name: "配信の終了",
			setUp: func(world *organizeWorld) {
				world.respond = func(post int, w http.ResponseWriter, _ *http.Request) {
					replyError(w, http.StatusForbidden, "liveChatEnded", world.receivedPosts()[post-1])
				}
			},
			want: repliesLogs(allReplies, skipped, "", ""),
		},
		{
			name: "応答がなく、残りを打ち切り",
			setUp: func(world *organizeWorld) {
				world.respond = func(_ int, w http.ResponseWriter, r *http.Request) { hang(w, r) }
			},
			want: repliesLogs(allReplies[:1], failed, "timeout", ""),
		},
		{
			name: "席の確定の失敗",
			setUp: func(world *organizeWorld) {
				world.commit = func(context.Context, int) error {
					return status.Error(codes.Unavailable, strings.Join(allReplies, " ")+privateWorkName)
				}
			},
		},
		{
			name: "席の読み取りの失敗",
			setUp: func(world *organizeWorld) {
				world.listing = func(bool) error {
					return status.Error(codes.Unavailable, strings.Join(allReplies, " ")+privateWorkName)
				}
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				world := newOrganizeWorld(t)
				tt.setUp(world)

				logs := world.run().allLogs

				var got []replyLog
				for line := range strings.Lines(logs) {
					var entry replyLog
					require.NoError(t, json.Unmarshal([]byte(line), &entry))
					if entry.ReplyKind != "" {
						got = append(got, entry)
					}
				}
				assert.Equal(t, tt.want, got)
				for _, private := range append([]string{"メンバー退室", "メンバー再開", "一般退室", "一般再開", privateWorkName, "さん", "番席"}, allReplies...) {
					assert.NotContains(t, logs, private)
				}
			})
		})
	}
}
