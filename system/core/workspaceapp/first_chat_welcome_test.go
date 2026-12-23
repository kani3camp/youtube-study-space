package workspaceapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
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
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
	"app.modules/core/youtubebot"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

const (
	// 案内を出す組（SHA-256 の先頭の 1 バイトが偶数）の利用者 ID。
	firstChatTargetUserA = "UC_first_a" // 先頭 0x2c
	firstChatTargetUserB = "UC_first_b" // 先頭 0xae
	// 案内を出さない組（奇数）の利用者 ID。
	firstChatHoldoutUser = "UC_first_d" // 先頭 0x37

	firstChatWelcomeReply = "@テストユーザー さん、ようこそ👋 席に座るなら「!in」や「!in 数学」と送ると、空いている席に名前が出ます。終わったら「!out」です"
	firstChatLiveChatID   = "source-live-chat"
)

// firstChatWelcomeHarness は、登録済みの利用者を覚える偽の Repository で ProcessMessage を通す。
// 利用者の読み取り・作成のほかの呼び出し（座席の書き込みなど）は gomock が失敗として検出する。
type firstChatWelcomeHarness struct {
	app             *WorkspaceApp
	now             time.Time
	posts           []string
	registered      map[string]bool
	created         []string
	postErr         error
	welcomeAttempts int
}

func newFirstChatWelcomeHarness(t *testing.T, transactionAttempts int) *firstChatWelcomeHarness {
	t.Helper()
	require.NoError(t, i18n.LoadLocaleFolderFS())

	ctrl := gomock.NewController(t)
	h := &firstChatWelcomeHarness{
		now:        time.Date(2026, time.December, 20, 10, 0, 0, 0, timeutil.JapanLocation()),
		registered: map[string]bool{},
	}

	mockDB := mock_repository.NewMockRepository(ctrl)
	mockDB.EXPECT().FirestoreClient().Return(retryingDBClient(ctrl, transactionAttempts, nil)).AnyTimes()
	mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ *firestore.Transaction, userID string) (repository.UserDoc, error) {
			if !h.registered[userID] {
				return repository.UserDoc{}, status.Error(codes.NotFound, "not found")
			}
			return repository.UserDoc{}, nil
		}).AnyTimes()
	mockDB.EXPECT().CreateUser(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ *firestore.Transaction, userID string, _ repository.UserDoc) error {
			h.registered[userID] = true
			h.created = append(h.created, userID)
			return nil
		}).AnyTimes()

	mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, message string) error {
			h.posts = append(h.posts, message)
			return nil
		}).AnyTimes()
	mockLiveChatBot.EXPECT().PostMessageOnce(gomock.Any(), firstChatLiveChatID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, message string) error {
			h.welcomeAttempts++
			if h.postErr != nil {
				return h.postErr
			}
			h.posts = append(h.posts, message)
			return nil
		}).AnyTimes()

	h.app = h.newApp(mockDB, mockLiveChatBot)
	return h
}

// newApp は、利用者の記録（registered）を共有したまま、メモリ上の状態（頻度の制限）を持たない App を作る。
// 作り直すことで、Bot の再起動を表す。
func (h *firstChatWelcomeHarness) newApp(db repository.Repository, bot youtubebot.LiveChatBot) *WorkspaceApp {
	return &WorkspaceApp{
		Configs: &Configs{
			Constants: repository.ConstantsConfigDoc{
				MinWorkTimeMin: 10,
				MaxWorkTimeMin: 360,
			},
			LiveChatBotChannelID: testBotChannelID,
		},
		Repository:    db,
		LiveChatBot:   bot,
		alertOwnerBot: &spyMessageBot{},
		nowFunc:       func() time.Time { return h.now },
	}
}

// restart は Bot の再起動を表す。Firestore の利用者の記録は残り、頻度の制限は消える。
func (h *firstChatWelcomeHarness) restart() {
	h.app = h.newApp(h.app.Repository, h.app.LiveChatBot)
}

func (h *firstChatWelcomeHarness) send(t *testing.T, userID, message string) {
	t.Helper()
	h.sendAs(t, userID, message, false, false)
}

func (h *firstChatWelcomeHarness) sendAs(t *testing.T, userID, message string, isModerator, isOwner bool) {
	t.Helper()
	ctx := WithSourceLiveChatID(t.Context(), firstChatLiveChatID)
	require.NoError(t, h.app.ProcessMessage(ctx, NGWordConfig{}, message, userID, "テストユーザー", "", isModerator, isOwner, false))
}

func (h *firstChatWelcomeHarness) takePosts() []string {
	posts := h.posts
	h.posts = nil
	return posts
}

func TestFirstChatWelcomeTarget_IsStableHalfSplit(t *testing.T) {
	// SHA-256 の先頭の 1 バイトの偶奇で決まる。BigQuery の
	// MOD(TO_CODE_POINTS(SHA256(user_id))[OFFSET(0)], 2) = 0 と同じ組になることを、固定の値で確かめる。
	fixed := []struct {
		userID string
		want   bool
	}{
		{userID: "UC_first_a", want: true},                // 0x2c
		{userID: "UC_first_b", want: true},                // 0xae
		{userID: "UC_first_c", want: true},                // 0x22
		{userID: "UC_first_d", want: false},               // 0x37
		{userID: "UC_first_e", want: false},               // 0xb7
		{userID: "UC0000000000000000000000", want: false}, // 0x5b
		{userID: "UCabcdefghijklmnopqrstuv", want: true},  // 0x3c
	}
	for _, tt := range fixed {
		for range 3 {
			assert.Equal(t, tt.want, firstChatWelcomeTarget(tt.userID), tt.userID)
		}
	}

	// 多数の ID で、おおよそ半分ずつに分かれる。
	const n = 10000
	targets := 0
	for i := range n {
		if firstChatWelcomeTarget(fmt.Sprintf("UC_split_%05d", i)) {
			targets++
		}
	}
	assert.InDelta(t, n/2, targets, n*0.03, "案内を出す組の人数")
}

func TestProcessMessage_FirstChatWelcome_RepliesOnlyToFirstNonCommandMessage(t *testing.T) {
	h := newFirstChatWelcomeHarness(t, 1)

	h.send(t, firstChatTargetUserA, "初見です、よろしくお願いします")
	assert.Equal(t, []string{firstChatWelcomeReply}, h.takePosts(), "初めての発言には案内を返す")
	assert.Equal(t, []string{firstChatTargetUserA}, h.created)

	// 連投しても、2 回目以降は登録済みなので返さない。時刻を進めて頻度の制限の影響を除いても同じ。
	h.send(t, firstChatTargetUserA, "入室したいです")
	h.now = h.now.Add(24 * time.Hour)
	h.send(t, firstChatTargetUserA, "どうやって参加するの？")
	assert.Empty(t, h.takePosts(), "2 回目以降の発言には返さない")
}

func TestProcessMessage_FirstChatWelcome_SkipsHoldoutGroup(t *testing.T) {
	h := newFirstChatWelcomeHarness(t, 1)

	h.send(t, firstChatHoldoutUser, "初見です")

	assert.Empty(t, h.takePosts(), "比べるために案内しない組には返さない")
	assert.Equal(t, []string{firstChatHoldoutUser}, h.created, "登録はこれまでどおり行う")
}

func TestProcessMessage_FirstChatWelcome_DoesNotReplyToCommands(t *testing.T) {
	// 初めての発言がコマンド（`!` で始まる、書き方の誤りを含む）なら、案内は返さない。
	// 存在しないコマンドと、書き方の誤りの返信が出る発言で確かめる（どちらも座席には触れない）。
	tests := []struct {
		name    string
		message string
		want    []string
	}{
		{name: "unknown_command", message: "!hello", want: nil},
		{name: "parse_error", message: "!in min=１０", want: []string{"@テストユーザー さん、min=の値を確認してください🔍"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newFirstChatWelcomeHarness(t, 1)

			h.send(t, firstChatTargetUserA, tt.message)

			assert.Equal(t, tt.want, h.takePosts())
			assert.Equal(t, []string{firstChatTargetUserA}, h.created)

			// 登録済みになったので、その後の普通の発言にも返さない。
			h.now = h.now.Add(time.Hour)
			h.send(t, firstChatTargetUserA, "こんにちは")
			assert.Empty(t, h.takePosts())
		})
	}
}

func TestProcessMessage_FirstChatWelcome_MissingPrefixHintTakesPrecedence(t *testing.T) {
	h := newFirstChatWelcomeHarness(t, 1)

	h.send(t, firstChatTargetUserA, "in 117")

	assert.Equal(t, []string{"@テストユーザー さん、席を選ぶなら「!117」、席をおまかせにするなら「!in」と入力してください🪑"}, h.takePosts(),
		"同じ発言に 2 通は返さない")
}

func TestProcessMessage_FirstChatWelcome_SkipsModeratorsAndOwner(t *testing.T) {
	h := newFirstChatWelcomeHarness(t, 1)

	h.sendAs(t, firstChatTargetUserA, "こんにちは", true, false)
	h.now = h.now.Add(time.Hour)
	h.sendAs(t, firstChatTargetUserB, "こんにちは", false, true)

	assert.Empty(t, h.takePosts())
}

func TestProcessMessage_FirstChatWelcome_TransactionRetryUsesLastAttempt(t *testing.T) {
	// 1 回目の試行で作成し、2 回目の試行では（ほかの処理が作ったなどで）登録済みと読めた場合は、
	// 最後に成功した試行では作っていないので返さない。
	h := newFirstChatWelcomeHarness(t, 2)

	h.send(t, firstChatTargetUserA, "こんにちは")

	assert.Empty(t, h.takePosts())
}

func TestProcessMessage_FirstChatWelcome_GlobalRateLimit(t *testing.T) {
	h := newFirstChatWelcomeHarness(t, 1)

	// 2 人がほぼ同時に初めて発言しても、全体の最短間隔の内には 1 通だけ返す。
	h.send(t, firstChatTargetUserA, "こんにちは")
	h.now = h.now.Add(time.Second)
	h.send(t, firstChatTargetUserB, "こんばんは")

	assert.Equal(t, []string{firstChatWelcomeReply}, h.takePosts())
	assert.Equal(t, []string{firstChatTargetUserA, firstChatTargetUserB}, h.created, "返さなかった人も登録はする")
}

func TestFirstChatWelcomeReply_FitsInOneMessage(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	// YouTube の表示名は長くても数十文字。長めの名前でも 1 通に収まる。
	name := "とても長い名前のテストユーザーのアカウント名ですよ"
	h := newFirstChatWelcomeHarness(t, 1)
	ctx := WithSourceLiveChatID(t.Context(), firstChatLiveChatID)
	require.NoError(t, h.app.ProcessMessage(ctx, NGWordConfig{}, "こんにちは", firstChatTargetUserA, name, "", false, false, false))

	posts := h.takePosts()
	require.Len(t, posts, 1)
	assert.LessOrEqual(t, utf8.RuneCountInString(posts[0]), youtubebot.MaxLiveChatMessageLength)
}

func TestProcessMessage_FirstChatWelcome_AtMostOnceWhenPostingFails(t *testing.T) {
	// 投稿に失敗しても登録は残るので、同じ人のその後の発言にも案内を返さない。
	h := newFirstChatWelcomeHarness(t, 1)
	h.postErr = errors.New("synthetic post failure")

	h.send(t, firstChatTargetUserA, "こんにちは")

	assert.Equal(t, 1, h.welcomeAttempts)
	assert.Empty(t, h.takePosts())
	assert.Equal(t, []string{firstChatTargetUserA}, h.created)

	h.postErr = nil
	h.now = h.now.Add(time.Hour)
	h.send(t, firstChatTargetUserA, "まだですか")
	assert.Empty(t, h.takePosts(), "欠けた案内を後から送り直さない")
	assert.Equal(t, 1, h.welcomeAttempts)
}

func TestProcessMessage_FirstChatWelcome_NotRecoveredAfterRestart(t *testing.T) {
	// 登録が確定した後、案内を投稿する前に Bot が止まった場合（ここでは投稿が失敗した状態で表す）、
	// 再起動して同じ発言をもう一度処理しても、登録済みなので案内しない（欠けることを許し、二重には出さない）。
	h := newFirstChatWelcomeHarness(t, 1)
	h.postErr = context.Canceled

	h.send(t, firstChatTargetUserA, "こんにちは")
	require.Empty(t, h.takePosts())

	h.restart()
	h.postErr = nil
	h.send(t, firstChatTargetUserA, "こんにちは")

	assert.Empty(t, h.takePosts())
	assert.Equal(t, 1, h.welcomeAttempts)
}

func TestProcessMessage_ReplyAttemptsWhenYouTubeResponseIsLost(t *testing.T) {
	const activeChatID = "active-live-chat"
	const parseReply = "@テストユーザー さん、min=の値を確認してください🔍"
	type post struct{ chatID, text string }
	tests := []struct {
		name, input string
		want        []post
	}{
		{
			name: "first chat welcome", input: "こんにちは",
			want: []post{{firstChatLiveChatID, firstChatWelcomeReply}},
		},
		{
			name: "ordinary reply", input: "!in min=１０",
			want: []post{{activeChatID, parseReply}, {activeChatID, parseReply}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			var posts []post
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !assert.Equal(t, http.MethodPost, r.Method) ||
					!assert.Equal(t, "/youtube/v3/liveChat/messages", r.URL.Path) {
					http.NotFound(w, r)
					return
				}
				var message youtube.LiveChatMessage
				if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&message)) ||
					!assert.NotNil(t, message.Snippet) ||
					!assert.NotNil(t, message.Snippet.TextMessageDetails) {
					http.Error(w, "invalid request", http.StatusBadRequest)
					return
				}
				mu.Lock()
				posts = append(posts, post{message.Snippet.LiveChatId, message.Snippet.TextMessageDetails.MessageText})
				first := len(posts) == 1
				mu.Unlock()
				if first {
					// 投稿を受理してから、応答を返さずに接続を閉じる。
					conn, _, err := http.NewResponseController(w).Hijack()
					if assert.NoError(t, err) {
						assert.NoError(t, conn.Close())
					}
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, err := fmt.Fprint(w, `{"id":"posted-message-id"}`)
				assert.NoError(t, err)
			}))
			t.Cleanup(server.Close)

			service, err := youtube.NewService(t.Context(),
				option.WithEndpoint(server.URL+"/"), option.WithHTTPClient(server.Client()), option.WithoutAuthentication())
			require.NoError(t, err)
			h := newFirstChatWelcomeHarness(t, 1)
			h.app.LiveChatBot = &youtubebot.YoutubeLiveChatBot{LiveChatID: activeChatID, BotYoutubeService: service}
			h.send(t, firstChatTargetUserA, tt.input)

			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, tt.want, posts)
		})
	}
}

func TestProcessMessage_FirstChatWelcome_ReprocessedMessageAfterRestartDoesNotDuplicate(t *testing.T) {
	// 案内を出した後に Bot が再起動し、同じ発言をもう一度処理しても、2通目は出さない。
	h := newFirstChatWelcomeHarness(t, 1)

	h.send(t, firstChatTargetUserA, "こんにちは")
	require.Equal(t, []string{firstChatWelcomeReply}, h.takePosts())

	h.restart()
	h.send(t, firstChatTargetUserA, "こんにちは")

	assert.Empty(t, h.takePosts())
}
