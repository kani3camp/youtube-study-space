package workspaceapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	"app.modules/core/repository"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

// fakeEntryTimeAI は OpenAI の代わりをする。外部へは接続せず、答えるまで要求を待たせる。
type fakeEntryTimeAI struct {
	mu      sync.Mutex
	asked   []string                 // 届いた作業名
	pending map[string][]chan string // 作業名ごとの、答えを待っている要求
}

func (f *fakeEntryTimeAI) Do(req *http.Request) (*http.Response, error) {
	var body struct {
		Input []struct {
			Content string `json:"content"`
		} `json:"input"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decode request: %w", err)
	}
	var sent struct {
		TypedAfterIn string `json:"typed_after_in"`
	}
	if err := json.Unmarshal([]byte(body.Input[1].Content), &sent); err != nil {
		return nil, fmt.Errorf("decode input: %w", err)
	}
	answer := make(chan string, 1)
	f.mu.Lock()
	f.asked = append(f.asked, sent.TypedAfterIn)
	f.pending[sent.TypedAfterIn] = append(f.pending[sent.TypedAfterIn], answer)
	f.mu.Unlock()

	select {
	case <-req.Context().Done():
		return nil, fmt.Errorf("synthetic timeout: %w", req.Context().Err())
	case text := <-answer:
		status := http.StatusOK
		if text == "" {
			status = http.StatusInternalServerError
		}
		payload, err := json.Marshal(map[string]any{
			"status": "completed",
			"output": []any{map[string]any{"content": []any{map[string]any{"type": "output_text", "text": text}}}},
		})
		if err != nil {
			return nil, fmt.Errorf("encode response: %w", err)
		}
		return &http.Response{
			StatusCode: status, Request: req,
			Header: http.Header{"Content-Type": {"application/json"}},
			Body:   io.NopCloser(strings.NewReader(string(payload))),
		}, nil
	}
}

// answer は、workName を聞いた要求のうち最初のものに text を答える。空なら HTTP 500 を返す。
func (f *fakeEntryTimeAI) answer(t *testing.T, workName, text string) {
	t.Helper()
	synctest.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	require.NotEmpty(t, f.pending[workName], "AI に聞いていない: %s", workName)
	f.pending[workName][0] <- text
	f.pending[workName] = f.pending[workName][1:]
}

func (f *fakeEntryTimeAI) askedNames() []string {
	synctest.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asked...)
}

func leaveAfter(minutes int, workName string) string {
	return fmt.Sprintf(`{"leave_after_minutes": %d, "work_name": %q}`, minutes, workName)
}

var (
	errSeatNotFound        = fmt.Errorf("synthetic: %w", status.Error(codes.NotFound, ""))
	errReadUserUnavailable = fmt.Errorf("synthetic: %w", status.Error(codes.Unavailable, ""))
)

// fakeSeatRepository は、席を覚える Repository。ここにない操作を呼ぶと panic する。
type fakeSeatRepository struct {
	repository.Repository

	db        repository.DBClient
	constants repository.ConstantsConfigDoc
	users     map[string]repository.UserDoc
	seats     map[bool]map[int]repository.SeatDoc // メンバー席か → 席番号 → 今の席
	entered   []repository.SeatDoc                // 入室した席（退室しても残る）
	seatReads int
	orders    []repository.OrderHistoryDoc

	failNextReadUser bool   // 次の ReadUser を 1 回だけ失敗させる
	onNextReadUser   func() // 次の ReadUser の間に 1 回だけ呼ぶ
}

func (r *fakeSeatRepository) FirestoreClient() repository.DBClient { return r.db }

func (r *fakeSeatRepository) ReadSystemConstantsConfig(context.Context, *firestore.Transaction) (repository.ConstantsConfigDoc, error) {
	return r.constants, nil
}

func (r *fakeSeatRepository) ReadUser(_ context.Context, _ *firestore.Transaction, userID string) (repository.UserDoc, error) {
	if during := r.onNextReadUser; during != nil {
		r.onNextReadUser = nil
		during()
	}
	if r.failNextReadUser {
		r.failNextReadUser = false
		return repository.UserDoc{}, errReadUserUnavailable
	}
	return r.users[userID], nil
}

func (r *fakeSeatRepository) ReadGeneralSeats(context.Context) ([]repository.SeatDoc, error) {
	return slices.Collect(maps.Values(r.seats[false])), nil
}

func (r *fakeSeatRepository) ReadMemberSeats(context.Context) ([]repository.SeatDoc, error) {
	return slices.Collect(maps.Values(r.seats[true])), nil
}

func (r *fakeSeatRepository) ReadSeat(_ context.Context, _ *firestore.Transaction, seatID int, isMember bool) (repository.SeatDoc, error) {
	if seat, ok := r.seats[isMember][seatID]; ok {
		return seat, nil
	}
	return repository.SeatDoc{}, errSeatNotFound
}

func (r *fakeSeatRepository) ReadSeatWithUserID(_ context.Context, _ *firestore.Transaction, userID string, isMember bool) (repository.SeatDoc, error) {
	r.seatReads++
	for _, seat := range r.seats[isMember] {
		if seat.UserID == userID {
			return seat, nil
		}
	}
	return repository.SeatDoc{}, errSeatNotFound
}

func (r *fakeSeatRepository) CreateSeat(_ *firestore.Transaction, seat repository.SeatDoc, isMember bool) error {
	r.seats[isMember][seat.SeatID] = seat
	r.entered = append(r.entered, seat)
	return nil
}

func (r *fakeSeatRepository) UpdateSeat(_ context.Context, _ *firestore.Transaction, seat repository.SeatDoc, isMember bool) error {
	r.seats[isMember][seat.SeatID] = seat
	return nil
}

func (r *fakeSeatRepository) DeleteSeat(_ context.Context, _ *firestore.Transaction, seatID int, isMember bool) error {
	delete(r.seats[isMember], seatID)
	return nil
}

func (r *fakeSeatRepository) CountUserOrdersOfTheDay(context.Context, string, time.Time) (int64, error) {
	return 0, nil
}

func (r *fakeSeatRepository) CreateOrderHistoryDoc(_ context.Context, _ *firestore.Transaction, order repository.OrderHistoryDoc) error {
	r.orders = append(r.orders, order)
	return nil
}

func (r *fakeSeatRepository) ReadSeatLimitsWHITEListWithSeatIDAndUserID(_ context.Context, seatID int, userID string, _ bool) ([]repository.SeatLimitDoc, error) {
	return []repository.SeatLimitDoc{{SeatID: seatID, UserID: userID, Until: time.Now().Add(time.Hour)}}, nil
}

func (r *fakeSeatRepository) ReadSeatLimitsBLACKListWithSeatIDAndUserID(context.Context, int, string, bool) ([]repository.SeatLimitDoc, error) {
	return nil, nil
}

func (r *fakeSeatRepository) ReadWorkStateSegmentsBySessionID(context.Context, string) ([]repository.WorkSegmentDoc, error) {
	return nil, nil
}

func (r *fakeSeatRepository) CreateWorkSegmentDoc(context.Context, *firestore.Transaction, repository.WorkSegmentDoc) error {
	return nil
}

func (r *fakeSeatRepository) CreateUserActivityDoc(context.Context, *firestore.Transaction, repository.UserActivityDoc) error {
	return nil
}

func (r *fakeSeatRepository) UpdateUserLastEnteredDate(*firestore.Transaction, string, time.Time) error {
	return nil
}

func (r *fakeSeatRepository) UpdateUserLastExitedDate(*firestore.Transaction, string, time.Time) error {
	return nil
}

func (r *fakeSeatRepository) UpdateUserTotalTime(*firestore.Transaction, string, int, int) error {
	return nil
}

func (r *fakeSeatRepository) UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(context.Context, *firestore.Transaction, string, bool, time.Time) error {
	return nil
}

// entryTimeHarness は、ProcessMessage から入室までを、偽の AI・席・時計で通して確かめる。
type entryTimeHarness struct {
	app     *WorkspaceApp
	ai      *fakeEntryTimeAI
	repo    *fakeSeatRepository
	ngWords NGWordConfig
	logs    *bytes.Buffer
	posts   []string
	banned  []string
	banErr  error
	toMods  *spyMessageBot
	toOwner *spyMessageBot
}

// viewer は、発言する人。
type viewer struct {
	id                           string
	isModerator, isOwner, member bool
}

var (
	viewerA = viewer{id: "A"}
	viewerB = viewer{id: "B"}
)

func onModeEnv(name string) string {
	return map[string]string{"ENTRY_TIME_AI_MODE": "on", "OPENAI_API_KEY": "test-key"}[name]
}

// runEntryTimeTest は、機能を有効にした Bot を、偽の時計の中で動かす。
func runEntryTimeTest(t *testing.T, f func(t *testing.T, h *entryTimeHarness)) {
	t.Helper()
	require.NoError(t, i18n.LoadLocaleFolderFS())
	logs := captureSlog(t)
	synctest.Test(t, func(t *testing.T) {
		h := newEntryTimeHarness(t, logs)
		h.app.StartEntryTimeAI(t.Context(), onModeEnv)
		f(t, h)
		time.Sleep(time.Minute) // 答えを待たせたままの通信を、締め切りで終わらせる
	})
}

func newEntryTimeHarness(t *testing.T, logs *bytes.Buffer) *entryTimeHarness {
	t.Helper()
	ctrl := gomock.NewController(t)
	constants := repository.ConstantsConfigDoc{
		YoutubeMembershipEnabled: true, MaxSeats: 300, MemberMaxSeats: 300, MaxDailyOrderCount: 5,
		MinWorkTimeMin: 5, MaxWorkTimeMin: 360, DefaultWorkTimeMin: 120,
	}
	users := map[string]repository.UserDoc{}
	for _, id := range []string{"A", "B"} {
		users[id] = repository.UserDoc{IsContinuousActive: true}
	}
	h := &entryTimeHarness{
		ai: &fakeEntryTimeAI{pending: map[string][]chan string{}},
		repo: &fakeSeatRepository{
			db: retryingDBClient(ctrl, 1, nil), constants: constants, users: users,
			seats: map[bool]map[int]repository.SeatDoc{false: {}, true: {}},
		},
		logs: logs, toMods: &spyMessageBot{}, toOwner: &spyMessageBot{},
	}
	bot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	bot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, message string) error {
		h.posts = append(h.posts, message)
		return nil
	}).AnyTimes()
	bot.EXPECT().BanUser(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, userID string) error {
		h.banned = append(h.banned, userID)
		return h.banErr
	}).AnyTimes()
	h.app = &WorkspaceApp{
		Configs:             &Configs{Constants: constants, LiveChatBotChannelID: testBotChannelID},
		Repository:          h.repo,
		LiveChatBot:         bot,
		alertOwnerBot:       h.toOwner,
		alertModeratorsBot:  h.toMods,
		logModeratorsBot:    h.toMods,
		SortedMenuItems:     []repository.MenuDoc{{Code: "coffee", Name: "コーヒー"}},
		entryTimeHTTPClient: h.ai,
	}
	return h
}

func (h *entryTimeHarness) say(t *testing.T, v viewer, message string) {
	t.Helper()
	require.NoError(t, h.process(t, v, message))
}

// sayWithTemporaryFailure は、コマンドを実行する前の、利用者の読み取りが一時的に失敗する発言をする。
func (h *entryTimeHarness) sayWithTemporaryFailure(t *testing.T, v viewer, message string) {
	t.Helper()
	h.repo.failNextReadUser = true
	require.Error(t, h.process(t, v, message))
}

func (h *entryTimeHarness) process(t *testing.T, v viewer, message string) error {
	t.Helper()
	// 入室の返信に本人の名前が出るように、表示名を ID から作る。
	return h.app.ProcessMessage(t.Context(), h.ngWords, message, v.id, v.id+"さま", "https://example.com/"+v.id, v.isModerator, v.isOwner, v.member)
}

// receiveResult は、届いた答えを 1 件、ポーリングの待ちと同じように処理する。
func (h *entryTimeHarness) receiveResult(t *testing.T) {
	t.Helper()
	synctest.Wait()
	select {
	case result := <-h.app.EntryTimeResults():
		h.app.EnterWithTimeResult(t.Context(), result)
	default:
		t.Fatal("答えが届いていない")
	}
}

type entry struct {
	userID, workName string
	minutes          int
}

// entries は、入室した順に、本人・作業名・時間を返す。
func (h *entryTimeHarness) entries() []entry {
	var entries []entry
	for _, seat := range h.repo.entered {
		entries = append(entries, entry{seat.UserID, seat.WorkName, int(seat.Until.Sub(seat.EnteredAt).Minutes())})
	}
	return entries
}

func (h *entryTimeHarness) seated() []string {
	var users []string
	for _, seats := range h.repo.seats {
		for _, seat := range seats {
			users = append(users, seat.UserID)
		}
	}
	slices.Sort(users)
	return users
}

// A の答えを待つ間も B は入室でき、A は発言した時点の本人の名前・画像・権限で入室する。
func TestEntryTimeAI_OnlyTheWriterWaits(t *testing.T) {
	runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
		h.say(t, viewer{id: "A", member: true}, "/in 漢検 35分")
		assert.Empty(t, h.posts, "A は答えを待つ")

		h.say(t, viewerB, "!in 簿記")
		assert.Equal(t, []entry{{"B", "簿記", 120}}, h.entries(), "B は待たない")

		h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
		h.receiveResult(t)

		assert.Equal(t, []entry{{"B", "簿記", 120}, {"A", "漢検", 35}}, h.entries())
		require.Len(t, h.repo.seats[true], 1, "メンバーの A はメンバー席に座る")
		require.Len(t, h.repo.seats[false], 1, "B は一般席に座る")
		for _, seat := range h.repo.seats[true] {
			assert.Equal(t, "Aさま", seat.UserDisplayName)
			assert.Equal(t, "https://example.com/A", seat.UserProfileImageURL)
		}
		require.Len(t, h.posts, 2)
		assert.Contains(t, h.posts[1], "@Aさま さんが作業を始めました")
		assert.Contains(t, h.posts[1], "「35分」を作業時間として読み取りました")
		assert.Equal(t, processedUser{id: "B", displayName: "Bさま", profileImageURL: "https://example.com/B"}, h.app.processedUser(),
			"処理中の本人の情報を A のまま残さない")
		for _, text := range []string{"漢検", "簿記", "35分", "Aさま", "test-key"} {
			assert.NotContains(t, entryTimeAILogLines(h.logs), text)
		}
	})
}

// 届いていた答えは、次の人の発言を処理する前に済ませる。
func TestEntryTimeAI_ReadyResultIsHandledBetweenMessages(t *testing.T) {
	runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
		h.say(t, viewerA, "!in 漢検 35分")
		h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
		synctest.Wait()

		h.say(t, viewerB, "!in 簿記")

		assert.Equal(t, []entry{{"A", "漢検", 35}, {"B", "簿記", 120}}, h.entries())
		assert.Contains(t, h.posts[1], "@Bさま")
	})
}

// 他の人の発言を処理している途中に届いた答えは、その発言の後で済ませる。途中で入室すると、その人の処理の前提（席の空きなど）が変わる。
func TestEntryTimeAI_ResultDuringAnotherMessageIsHandledAfterIt(t *testing.T) {
	runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
		h.say(t, viewerA, "!in 漢検 35分")
		h.repo.onNextReadUser = func() {
			h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
			synctest.Wait()
		}

		h.say(t, viewerB, "!in 簿記")
		assert.Equal(t, []entry{{"B", "簿記", 120}}, h.entries())

		h.say(t, viewerB, "こんにちは")
		assert.Equal(t, []entry{{"B", "簿記", 120}, {"A", "漢検", 35}}, h.entries())
	})
}

// 待っている本人の次のコマンドは、発言の順番どおりに処理し、遅れて届いた答えで入り直さない。
func TestEntryTimeAI_NextCommandOfTheWriterKeepsTheOrder(t *testing.T) {
	tests := []struct {
		name        string
		next        string
		wantEntries []entry
		wantSeated  []string
		wantWork    string
		wantOrders  int
		wantReplies []string // 返信の順番。それぞれに含まれる文
	}{
		{"退室", "!out", []entry{{"A", "漢検 35分", 120}}, nil, "", 0, []string{"作業を始めました", "退室しました"}},
		{"作業名を変える入室", "!in 簿記", []entry{{"A", "漢検 35分", 120}}, []string{"A"}, "簿記", 0, []string{"作業を始めました", "座っています"}},
		{"もう一度同じ入室", "!in 漢検 35分", []entry{{"A", "漢検 35分", 120}}, []string{"A"}, "漢検 35分", 0, []string{"作業を始めました", "座っています"}},
		{"注文", "!order 1", []entry{{"A", "漢検 35分", 120}}, []string{"A"}, "漢検 35分", 1, []string{"作業を始めました", "コーヒー"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
				h.say(t, viewerA, "!in 漢検 35分")
				h.say(t, viewerA, tt.next)

				check := func() {
					t.Helper()
					assert.Equal(t, tt.wantEntries, h.entries())
					assert.Equal(t, tt.wantSeated, h.seated())
					assert.Len(t, h.repo.orders, tt.wantOrders)
					require.Len(t, h.posts, len(tt.wantReplies))
					for i, want := range tt.wantReplies {
						assert.Contains(t, h.posts[i], want)
					}
					for _, seat := range h.repo.seats[false] {
						assert.Equal(t, tt.wantWork, seat.WorkName)
					}
				}
				check()

				h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
				h.receiveResult(t)
				check()
				assert.Equal(t, []string{"漢検 35分"}, h.ai.askedNames())
			})
		})
	}
}

// 退室したあとの新しい入室は、前の入室の遅れた答えと取り違えない。
func TestEntryTimeAI_LateResultDoesNotTouchANewerWait(t *testing.T) {
	runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
		h.say(t, viewerA, "!in 漢検 35分")
		h.say(t, viewerA, "!out")
		h.say(t, viewerA, "!in 簿記 50分")

		h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
		h.receiveResult(t)
		assert.Equal(t, []entry{{"A", "漢検 35分", 120}}, h.entries(), "前の答えでは入室しない")

		h.ai.answer(t, "簿記 50分", leaveAfter(50, "簿記"))
		h.receiveResult(t)
		assert.Equal(t, []entry{{"A", "漢検 35分", 120}, {"A", "簿記", 50}}, h.entries())
	})
}

// コマンドではない発言や、読めないコマンドでは、答えを待ち続ける。
func TestEntryTimeAI_KeepsWaitingThroughOrdinaryChat(t *testing.T) {
	runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
		h.say(t, viewerA, "!in 漢検 35分")
		h.say(t, viewerA, "よろしくお願いします")
		h.say(t, viewerA, "!よろしく")
		assert.Empty(t, h.entries())

		h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
		h.receiveResult(t)
		assert.Equal(t, []entry{{"A", "漢検", 35}}, h.entries())
	})
}

// 待っている間に本人の発言が禁止ワードに一致したら、YouTube でのブロックに失敗しても、答えが届いても、Bot を止めるときも入室させない。
func TestEntryTimeAI_BlockedWriterNeverEnters(t *testing.T) {
	for name, banErr := range map[string]error{"ブロックできた": nil, "ブロックの失敗": errors.New("synthetic ban failure")} {
		t.Run(name, func(t *testing.T) {
			runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
				h.ngWords = NewNGWordConfig([]string{"禁止語"}, nil, nil, nil)
				h.banErr = banErr
				h.say(t, viewerA, "!in 漢検 35分")
				h.say(t, viewerA, "ふつうの会話に禁止語")
				require.Equal(t, []string{"A"}, h.banned)

				h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
				h.receiveResult(t)
				h.app.FinishWaitingEntries(t.Context())

				assert.Empty(t, h.entries())
				assert.Empty(t, h.posts)
			})
		})
	}
}

// waitingEntryModel は、`!in 漢検 35分` と発言して答えを待っている人が、その後どうなるべきかの手本。
type waitingEntryModel struct {
	waiting, answered, blocked bool
	seat                       string  // 座っている席の作業名。空なら座っていない
	entries                    []entry // 入室した順
}

func (m *waitingEntryModel) enter(workName string, minutes int) {
	m.waiting = false
	m.seat = workName
	m.entries = append(m.entries, entry{"A", workName, minutes})
}

// settle は、待っている入室があれば、届いた答えがあるときはそれを使い、ないときは発言のとおりに済ませる。
func (m *waitingEntryModel) settle() {
	switch {
	case m.waiting && m.answered:
		m.enter("漢検", 35)
	case m.waiting:
		m.enter("漢検 35分", 120)
	}
}

// settleIfAnswered は、答えが届いているときだけ、待っている入室を済ませる。
func (m *waitingEntryModel) settleIfAnswered() {
	if m.answered {
		m.settle()
	}
}

// 答えの到着・本人や他の人の発言・Bot の停止が、どの順番で起きても、待っている入室は 1 回だけ済むか、取りやめになる。
// ブロックの対象になった人と、退室しようとした人を、後から入室させない。
func TestEntryTimeAI_EveryOrderOfAnswerMessagesAndStop(t *testing.T) {
	type step struct {
		name  string
		do    func(t *testing.T, h *entryTimeHarness)
		model func(m *waitingEntryModel)
	}
	nothing := func(*waitingEntryModel) {}
	say := func(message string) func(*testing.T, *entryTimeHarness) {
		return func(t *testing.T, h *entryTimeHarness) { t.Helper(); h.say(t, viewerA, message) }
	}
	// ブロックの対象になった後の発言は、利用者の読み取りまで進まないので、一時的な失敗も起きない。
	sayFailing := func(message string) func(*testing.T, *entryTimeHarness) {
		return func(t *testing.T, h *entryTimeHarness) {
			t.Helper()
			if len(h.banned) > 0 {
				h.say(t, viewerA, message)
				return
			}
			h.sayWithTemporaryFailure(t, viewerA, message)
		}
	}
	sayBanned := func(banErr error) func(*testing.T, *entryTimeHarness) {
		return func(t *testing.T, h *entryTimeHarness) {
			t.Helper()
			h.banErr = banErr
			h.say(t, viewerA, "ふつうの会話に禁止語")
		}
	}
	// ブロックの対象になった人は、座っていれば席からも外れる。
	ban := func(m *waitingEntryModel) { m.waiting, m.blocked, m.seat = false, true, "" }
	// fromA は、本人の発言の効果。ブロックの対象になった後は何も起きない。
	fromA := func(effect func(m *waitingEntryModel)) func(*waitingEntryModel) {
		return func(m *waitingEntryModel) {
			if !m.blocked {
				effect(m)
			}
		}
	}
	steps := []step{
		{"会話", say("よろしくお願いします"), fromA((*waitingEntryModel).settleIfAnswered)},
		{"会話(失敗)", sayFailing("よろしくお願いします"), nothing},
		{"知らないコマンド", say("!よろしく"), fromA((*waitingEntryModel).settleIfAnswered)},
		{"誤った入室", say("!in min=abc"), fromA((*waitingEntryModel).settleIfAnswered)},
		{"退室", say("!out"), fromA(func(m *waitingEntryModel) { m.settle(); m.seat = "" })},
		{"退室(失敗)", sayFailing("!out"), fromA(func(m *waitingEntryModel) { m.waiting = false })},
		{"別の入室", say("!in 簿記"), fromA(func(m *waitingEntryModel) {
			m.settle()
			if m.seat == "" {
				m.enter("簿記", 120)
			}
			m.seat = "簿記"
		})},
		{"別の入室(失敗)", sayFailing("!in 簿記"), nothing},
		{"注文", say("!order 1"), fromA((*waitingEntryModel).settle)},
		{"注文(失敗)", sayFailing("!order 1"), nothing},
		{"禁止語", sayBanned(nil), ban},
		{"禁止語(ブロックの失敗)", sayBanned(errors.New("synthetic ban failure")), ban},
		{"他の人の会話", func(t *testing.T, h *entryTimeHarness) { t.Helper(); h.say(t, viewerB, "こんにちは") }, (*waitingEntryModel).settleIfAnswered},
		{"待ち時間", func(t *testing.T, h *entryTimeHarness) { t.Helper(); h.app.enterReadyEntries(t.Context()) }, (*waitingEntryModel).settleIfAnswered},
	}
	stop := step{"停止", func(t *testing.T, h *entryTimeHarness) { t.Helper(); h.app.FinishWaitingEntries(t.Context()) }, (*waitingEntryModel).settle}

	var orders [][]step
	for _, first := range steps {
		orders = append(orders, []step{first, stop})
		for _, second := range steps {
			orders = append(orders, []step{first, second, stop})
		}
	}
	for _, order := range orders {
		for answerAt := range len(order) + 1 { // order の何番目の前に答えが届くか。最後は、止めた後
			var names []string
			for _, step := range order {
				names = append(names, step.name)
			}
			name := strings.Join(slices.Insert(names, answerAt, "答え"), "→")
			t.Run(name, func(t *testing.T) {
				runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
					h.ngWords = NewNGWordConfig([]string{"禁止語"}, nil, nil, nil)
					h.say(t, viewerA, "!in 漢検 35分")
					model := &waitingEntryModel{waiting: true}
					for i := range len(order) + 1 {
						if i == answerAt {
							h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
							synctest.Wait()
							model.answered = true
						}
						if i < len(order) {
							order[i].do(t, h)
							order[i].model(model)
						}
					}
					h.app.enterReadyEntries(t.Context()) // 止めた後に届いた答えでは、何も起きない

					var seat string
					for _, taken := range h.repo.seats[false] {
						seat = taken.WorkName
					}
					assert.Equal(t, model.entries, h.entries())
					assert.Equal(t, model.seat, seat)
				})
			})
		}
	}
}

// 連投の上限で無視した退室でも、待っている入室は取りやめる。
func TestEntryTimeAI_RateLimitedExitCancelsTheWait(t *testing.T) {
	runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
		for range outCommandRate.burst {
			h.say(t, viewerA, "!out")
		}
		h.say(t, viewerA, "!in 漢検 35分")
		h.say(t, viewerA, "!out")
		h.app.FinishWaitingEntries(t.Context())
		assert.Empty(t, h.entries())
	})
}

// 禁止ワードに一致した入室は、YouTube でのブロックに失敗しても、外部へ送らず、入室も返信もしない。
func TestEntryTimeAI_BlockedEntryIsIgnoredEvenIfBanFails(t *testing.T) {
	runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
		h.ngWords = NewNGWordConfig([]string{"禁止語"}, nil, nil, nil)
		h.banErr = errors.New("synthetic ban failure")

		h.say(t, viewerA, "!in 禁止語 35分")
		h.app.FinishWaitingEntries(t.Context())

		assert.Empty(t, h.ai.askedNames())
		assert.Empty(t, h.entries())
		assert.Empty(t, h.posts)
	})
}

// 連投の上限を超えた入室は、外部へ送らず、席番号の案内もしない。上限の前に受け付けて答えを待っている入室は、そのまま済ませる。
func TestEntryTimeAI_RateLimitedEntryIsNotAsked(t *testing.T) {
	runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
		for range generalCommandRate.burst - 1 {
			h.say(t, viewerA, "!in min=abc")
		}
		h.say(t, viewerA, "!in 漢検 35分")
		h.posts = nil

		h.say(t, viewerA, "!in 簿記 40分")
		h.say(t, viewerA, "!in 117")
		assert.Equal(t, []string{"漢検 35分"}, h.ai.askedNames())
		assert.Empty(t, h.entries())
		assert.Empty(t, h.posts)

		h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
		h.receiveResult(t)
		assert.Equal(t, []entry{{"A", "漢検", 35}}, h.entries())
		assert.Len(t, h.posts, 1)
	})
}

// 読み取れなかったときは、発言のとおりに入室させる。本人への処罰やモデレーターへの通知はしない。
func TestEntryTimeAI_FallsBackToTheOriginalEntry(t *testing.T) {
	tests := []struct {
		name     string
		workName string
		answer   *string // nil なら答えない
		wantWait time.Duration
	}{
		{"時間切れ", "漢検 35分", nil, 5 * time.Second},
		{"エラー", "漢検 35分", new(""), 0},
		{"退室までの時間ではない", "漢検 35分", new(`{"leave_after_minutes": null, "work_name": "漢検 35分"}`), 0},
		{"分が違う", "漢検 35分", new(leaveAfter(30, "漢検")), 0},
		{"作業名に新しい言葉", "漢検 35分", new(leaveAfter(35, "漢検の勉強")), 0},
		{"形が違う", "漢検 35分", new("35分です"), 0},
		{"つながった作業名がブロック用の NG ワードに当たる", "あ35分い", new(leaveAfter(35, "あい")), 0},
		{"つながった作業名が通知用の NG ワードに当たる", "う35分え", new(leaveAfter(35, "うえ")), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
				h.ngWords = NewNGWordConfig([]string{"あい"}, nil, []string{"うえ"}, nil)
				start := time.Now()
				h.say(t, viewerA, "!in "+tt.workName)
				if tt.answer != nil {
					h.ai.answer(t, tt.workName, *tt.answer)
				}

				h.app.EnterWithTimeResult(t.Context(), <-h.app.EntryTimeResults())

				assert.Equal(t, tt.wantWait, time.Since(start))
				assert.Equal(t, []entry{{"A", tt.workName, 120}}, h.entries())
				require.Len(t, h.posts, 1)
				assert.NotContains(t, h.posts[0], "読み取りました")
				assert.Empty(t, h.banned)
				assert.Empty(t, h.toMods.messages)
				assert.Empty(t, h.toOwner.messagesWithError)
				assert.NotContains(t, entryTimeAILogLines(h.logs), tt.workName)
			})
		})
	}
}

// 対象外の入室は、外部へ送らず、待たせずに今までどおり処理する。
func TestEntryTimeAI_DoesNotAskAboutOtherEntries(t *testing.T) {
	tests := []struct {
		name      string
		viewer    viewer
		message   string
		setup     func(h *entryTimeHarness)
		wantEntry []entry
	}{
		{name: "時間がない", viewer: viewerA, message: "!in 漢検", wantEntry: []entry{{"A", "漢検", 120}}},
		{name: "席番号つき", viewer: viewerA, message: "!117 漢検 35分", wantEntry: []entry{{"A", "漢検 35分", 120}}},
		{name: "min の指定", viewer: viewerA, message: "!in 漢検 35分 min 60", wantEntry: []entry{{"A", "漢検 35分", 60}}},
		{name: "オーナー", viewer: viewer{id: "A", isOwner: true}, message: "!in 漢検 35分", wantEntry: []entry{{"A", "漢検 35分", 120}}},
		{name: "モデレーター", viewer: viewer{id: "A", isModerator: true}, message: "!in 漢検 35分", wantEntry: []entry{{"A", "漢検 35分", 120}}},
		{name: "メンバーでない人のメンバー席", viewer: viewerA, message: "/in 漢検 35分"},
		{name: "メンション", viewer: viewerA, message: "!in @someone と漢検 35分", wantEntry: []entry{{"A", "@someone と漢検 35分", 120}}},
		{name: "結合文字で終わるラベルのドメイン", viewer: viewerA, message: "!in हिन्दी.com を読む 35分", wantEntry: []entry{{"A", "हिन्दी.com を読む 35分", 120}}},
		{name: "結合文字を含むトップレベルドメイン", viewer: viewerA, message: "!in 例え.भारत を読む 35分", wantEntry: []entry{{"A", "例え.भारत を読む 35分", 120}}},
		{name: "記号で終わるラベルのドメイン", viewer: viewerA, message: "!in אב׳.com を読む 35分", wantEntry: []entry{{"A", "אב׳.com を読む 35分", 120}}},
		{name: "句点で区切ったドメイン", viewer: viewerA, message: "!in ตัวอย่าง。ไทย を読む 35分", wantEntry: []entry{{"A", "ตัวอย่าง。ไทย を読む 35分", 120}}},
		{name: "結合文字で終わるラベル（タイ語）", viewer: viewerA, message: "!in ที่.ไทย を読む 35分", wantEntry: []entry{{"A", "ที่.ไทย を読む 35分", 120}}},
		{name: "一覧にない名前", viewer: viewerA, message: "!in nas.local/資料を見る 35分", wantEntry: []entry{{"A", "nas.local/資料を見る 35分", 120}}},
		{name: "社内の名前", viewer: viewerA, message: "!in wiki.internal/研修資料を読む 35分", wantEntry: []entry{{"A", "wiki.internal/研修資料を読む 35分", 120}}},
		{name: "新しいトップレベルドメイン", viewer: viewerA, message: "!in x.web 35分", wantEntry: []entry{{"A", "x.web 35分", 120}}},
		{name: "助詞が続くドメイン", viewer: viewerA, message: "!in 例え.みんなの資料を読む 35分", wantEntry: []entry{{"A", "例え.みんなの資料を読む 35分", 120}}},
		{name: "ハイフンが続くドメイン", viewer: viewerA, message: "!in example.com-資料を読む 35分", wantEntry: []entry{{"A", "example.com-資料を読む 35分", 120}}},
		{name: "区切りをはさむふつうの文", viewer: viewerA, message: "!in 英語の長文。数学も 35分", wantEntry: []entry{{"A", "英語の長文。数学も 35分", 120}}},
		{name: "章と節", viewer: viewerA, message: "!in 第3章.練習問題 35分", wantEntry: []entry{{"A", "第3章.練習問題 35分", 120}}},
		{name: "短い IPv4 アドレス", viewer: viewerA, message: "!in 10.0.0.1 の設定 35分", wantEntry: []entry{{"A", "10.0.0.1 の設定 35分", 120}}},
		{name: "IPv6 のループバック", viewer: viewerA, message: "!in ::1 を見る 35分", wantEntry: []entry{{"A", "::1 を見る 35分", 120}}},
		{name: "IPv6 のリンクローカル", viewer: viewerA, message: "!in fe80::1 の設定 35分", wantEntry: []entry{{"A", "fe80::1 の設定 35分", 120}}},
		{name: "ポート付きのホスト名", viewer: viewerA, message: "!in localhost:8080 を開く 35分", wantEntry: []entry{{"A", "localhost:8080 を開く 35分", 120}}},
		{name: "UNC パス", viewer: viewerA, message: `!in \\study-nas\materials 35分`, wantEntry: []entry{{"A", `\\study-nas\materials 35分`, 120}}},
		{name: "パス", viewer: viewerA, message: "!in nas/share 35分", wantEntry: []entry{{"A", "nas/share 35分", 120}}},
		{name: "円記号で書いた UNC パス", viewer: viewerA, message: "!in ¥¥study-nas¥materials 35分", wantEntry: []entry{{"A", "¥¥study-nas¥materials 35分", 120}}},
		{name: "通知だけの NG ワード", viewer: viewerA, message: "!in 要注意 35分", wantEntry: []entry{{"A", "要注意 35分", 120}}, setup: func(h *entryTimeHarness) {
			h.ngWords = NewNGWordConfig(nil, nil, []string{"要注意"}, nil)
		}},
		{name: "半角にそろえるとブロック用の NG ワードに当たる", viewer: viewerA, message: "!in ＮＧ 35分", wantEntry: []entry{{"A", "ＮＧ 35分", 120}}, setup: func(h *entryTimeHarness) {
			h.ngWords = NewNGWordConfig([]string{"NG"}, nil, nil, nil)
		}},
		{name: "NG ワードの確認の失敗", viewer: viewerA, message: "!in 漢検 35分", wantEntry: []entry{{"A", "漢検 35分", 120}}, setup: func(h *entryTimeHarness) {
			h.ngWords = NewNGWordConfig([]string{"("}, nil, nil, nil)
		}},
		{name: "本人の既定の時間と同じ", viewer: viewerA, message: "!in 漢検 35分", wantEntry: []entry{{"A", "漢検 35分", 35}}, setup: func(h *entryTimeHarness) {
			h.repo.users["A"] = repository.UserDoc{IsContinuousActive: true, DefaultStudyMin: 35}
		}},
		{name: "すでに座っている", viewer: viewerA, message: "!in 漢検 35分", setup: func(h *entryTimeHarness) {
			now := time.Now()
			h.repo.seats[false][1] = repository.SeatDoc{
				SeatID: 1, UserID: "A", State: repository.WorkState, EnteredAt: now, CurrentStateStartedAt: now,
				CurrentSegmentStartedAt: now, Until: now.Add(time.Hour), CurrentStateUntil: now.Add(time.Hour),
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
				if tt.setup != nil {
					tt.setup(h)
				}

				h.say(t, tt.viewer, tt.message)

				assert.Empty(t, h.ai.askedNames())
				assert.Equal(t, tt.wantEntry, h.entries())
				assert.Len(t, h.posts, 1, "待たせずに返信する")
			})
		})
	}
}

// 区切りをはさまない作業名と、小数だけの作業名は AI へ聞く。
func TestEntryTimeAI_AsksAboutWorkNamesWithoutJoinedSeparators(t *testing.T) {
	for _, workName := range []string{"資格の勉強 35分", "英語の長文 35分", "1.5時間 数学"} {
		t.Run(workName, func(t *testing.T) {
			runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
				h.say(t, viewerA, "!in "+workName)
				assert.Equal(t, []string{workName}, h.ai.askedNames())
			})
		})
	}
}

// 同時件数と 1 時間の上限を超えた分は、外部へ送らず、待たせずに今までどおり入室させる。
func TestEntryTimeAI_LimitsRequests(t *testing.T) {
	sayAs := func(t *testing.T, h *entryTimeHarness, n int) {
		t.Helper()
		id := fmt.Sprintf("viewer-%d", n)
		h.repo.users[id] = repository.UserDoc{IsContinuousActive: true}
		h.say(t, viewer{id: id}, "!in 漢検 35分")
	}
	t.Run("同時件数", func(t *testing.T) {
		runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
			for n := range maxEntryTimeRequests {
				sayAs(t, h, n)
			}
			require.Empty(t, h.entries())

			h.say(t, viewerB, "!in 簿記")
			readsOfOrdinaryEntry := h.repo.seatReads - maxEntryTimeRequests*2 // 待っている人は、着席の確認で 2 回ずつ読む
			h.repo.seatReads = 0
			sayAs(t, h, 100)
			assert.Equal(t, []entry{{"B", "簿記", 120}, {"viewer-100", "漢検 35分", 120}}, h.entries())
			assert.Len(t, h.ai.askedNames(), maxEntryTimeRequests)
			assert.Equal(t, readsOfOrdinaryEntry, h.repo.seatReads, "上限のときは、ふつうの入室より多く席を読まない")

			// 待ちをやめた人の通信も、終わるまでは件数に数える。
			h.say(t, viewer{id: "viewer-0"}, "!out")
			sayAs(t, h, 101)
			assert.Len(t, h.ai.askedNames(), maxEntryTimeRequests)

			h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
			h.receiveResult(t)
			sayAs(t, h, 102)
			assert.Len(t, h.ai.askedNames(), maxEntryTimeRequests+1)
		})
	})
	t.Run("1時間の件数", func(t *testing.T) {
		runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
			for n := range entryTimeRequestsPerHour {
				sayAs(t, h, n)
				h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
				h.receiveResult(t)
			}
			require.Len(t, h.entries(), entryTimeRequestsPerHour)

			sayAs(t, h, 1000)
			assert.Equal(t, entry{"viewer-1000", "漢検 35分", 120}, h.entries()[entryTimeRequestsPerHour])
			assert.Len(t, h.ai.askedNames(), entryTimeRequestsPerHour)

			time.Sleep(time.Hour)
			sayAs(t, h, 1001)
			assert.Len(t, h.ai.askedNames(), entryTimeRequestsPerHour+1)
		})
	})
}

// 答えを受け取れないことが続いたら、しばらく聞かず、待たせずに今までどおり入室させる。
func TestEntryTimeAI_PausesAfterConsecutiveFailures(t *testing.T) {
	runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
		asked := 0
		ask := func(answer string) {
			t.Helper()
			id := fmt.Sprintf("viewer-%d", len(h.repo.entered))
			h.repo.users[id] = repository.UserDoc{IsContinuousActive: true}
			h.say(t, viewer{id: id}, "!in 漢検 35分")
			asked++
			require.Len(t, h.ai.askedNames(), asked)
			h.ai.answer(t, "漢検 35分", answer)
			h.receiveResult(t)
		}
		const failure = ""
		for range entryTimeFailureThreshold - 1 {
			ask(failure)
		}
		ask(`{"leave_after_minutes": null, "work_name": "漢検 35分"}`) // 答えが届けば、使わなくても数え直す
		for range entryTimeFailureThreshold {
			ask(failure)
		}

		entriesBefore := len(h.entries())
		h.say(t, viewerA, "!in 漢検 35分")
		assert.Len(t, h.ai.askedNames(), asked, "休止中は聞かない")
		require.Len(t, h.entries(), entriesBefore+1, "休止中は待たせない")
		assert.Equal(t, entry{"A", "漢検 35分", 120}, h.entries()[entriesBefore])
		assert.Equal(t, 1, strings.Count(h.logs.String(), "entry_time_ai_paused"))

		time.Sleep(entryTimePause)
		ask(leaveAfter(35, "漢検"))
		assert.Equal(t, 35, h.entries()[entriesBefore+1].minutes)
	})
}

// Bot を止める前に、待っている入室をすべて届いた順に済ませる。答えが届いていればそれを使い、なければ発言のとおりにする。
func TestEntryTimeAI_FinishWaitingEntries(t *testing.T) {
	runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
		h.repo.users["C"] = repository.UserDoc{IsContinuousActive: true}
		h.say(t, viewerA, "!in 漢検 35分")
		h.say(t, viewerB, "!in 簿記 50分")
		h.say(t, viewer{id: "C"}, "!in 英検 25分")
		h.ai.answer(t, "簿記 50分", leaveAfter(50, "簿記"))
		synctest.Wait()
		start := time.Now()

		h.app.FinishWaitingEntries(t.Context())

		assert.Zero(t, time.Since(start), "答えを待たない")
		assert.Equal(t, []entry{{"B", "簿記", 50}, {"A", "漢検 35分", 120}, {"C", "英検 25分", 120}}, h.entries())

		h.app.FinishWaitingEntries(t.Context())
		assert.Len(t, h.entries(), 3)
	})
}

// 有効にしない限り、外部へ 1 件も送らず、入室と返信は今までどおりになる。
func TestEntryTimeAI_OffSendsNothing(t *testing.T) {
	tests := []struct {
		name     string
		env      map[string]string
		wantWarn string
	}{
		{"未設定", map[string]string{"OPENAI_API_KEY": "test-key"}, ""},
		{"off", map[string]string{"ENTRY_TIME_AI_MODE": "off", "OPENAI_API_KEY": "test-key"}, ""},
		{"不正な値", map[string]string{"ENTRY_TIME_AI_MODE": "count-SECRET", "OPENAI_API_KEY": "test-key"}, "entry_time_ai_invalid_mode"},
		{"キーがない", map[string]string{"ENTRY_TIME_AI_MODE": "on"}, "entry_time_ai_missing_api_key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, i18n.LoadLocaleFolderFS())
			logs := captureSlog(t)
			synctest.Test(t, func(t *testing.T) {
				h := newEntryTimeHarness(t, logs)
				h.app.StartEntryTimeAI(t.Context(), func(name string) string { return tt.env[name] })

				h.say(t, viewerA, "!in 漢検 35分")
				h.app.FinishWaitingEntries(t.Context())

				assert.Nil(t, h.app.EntryTimeResults())
				assert.Empty(t, h.ai.askedNames())
				assert.Equal(t, []entry{{"A", "漢検 35分", 120}}, h.entries())
				require.Len(t, h.posts, 1)
				assert.Regexp(t, `^@Aさま さんが作業を始めました🔥（作業内容："漢検 35分"、最大120分、\d+番席）終わるときは「!out」で退室できます🚪$`, h.posts[0])
				if tt.wantWarn == "" {
					assert.NotContains(t, logs.String(), "entry_time_ai")
				} else {
					assert.Contains(t, logs.String(), tt.wantWarn)
				}
				assert.NotContains(t, logs.String(), "SECRET")
				assert.NotContains(t, logs.String(), "test-key")
			})
		})
	}
}

// 答えを待った入室の返信に失敗したとき、どの場面で処理しても、オーナーには !in の返信の失敗として知らせる。
func TestEntryTimeAI_FailedReplyIsReportedAsIn(t *testing.T) {
	tests := map[string]func(t *testing.T, h *entryTimeHarness){
		"ポーリングの待ち": func(t *testing.T, h *entryTimeHarness) {
			h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
			h.receiveResult(t)
		},
		"別の人の発言の前": func(t *testing.T, h *entryTimeHarness) {
			h.ai.answer(t, "漢検 35分", leaveAfter(35, "漢検"))
			synctest.Wait()
			h.say(t, viewerB, "こんにちは")
		},
		"本人の次のコマンドの前": func(t *testing.T, h *entryTimeHarness) { h.say(t, viewerA, "!out") },
		"停止の前":        func(t *testing.T, h *entryTimeHarness) { h.app.FinishWaitingEntries(t.Context()) },
	}
	for name, enter := range tests {
		t.Run(name, func(t *testing.T) {
			runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
				h.app.LiveChatBot = &scriptedLiveChatBot{err: quotaError()}
				h.say(t, viewerA, "!in 漢検 35分")

				enter(t, h)

				require.NotEmpty(t, h.toOwner.messages)
				assert.Contains(t, h.toOwner.messages[0], "チャットへの返信を送れませんでした（!in・")
				assert.NotContains(t, h.toOwner.messages[0], "漢検")
			})
		})
	}
}

// entryTimeAILogLines は、この機能が自分で出したログの行だけを返す。
// コマンド解析のログ（formatted string）は、端末での調査用に発言の本文を出す別の仕組みなので、
// この機能のログが作業名・答え・利用者を含まないことの検査からは除く。
func entryTimeAILogLines(logs *bytes.Buffer) string {
	var lines []string
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.Contains(line, "entry time") || strings.Contains(line, "entry_time") {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}
