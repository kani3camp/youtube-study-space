package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"
	"testing/synctest"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/seatcapacity"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

// seatControlStore は、席数の制御が使う Firestore の操作だけを持つメモリ上の Repository。
// ほかの操作は nil の Repository を呼んで panic するため、想定していない読み書きはテストの失敗になる。
type seatControlStore struct {
	repository.Repository
	client repository.DBClient

	snapshot        repository.SeatControlSnapshot
	readErr         error
	updateErr       error // 席数の更新の失敗
	deadlines       []time.Time
	afterSnapshot   func() // スナップショットを読んだ直後に割り込む、モニターなどの書き込み
	beforeSeatsRead func() // 席の一覧を読む直前に割り込む、モニターなどの書き込み
	seatedGeneral   int    // 調整のときに実際に座っている人数。スナップショットの人数より多いときだけ使う
	seatedMember    int
	desiredWrites   int
	transactions    int
	// beforeTransaction は、n 番目（1から）のトランザクションの直前に割り込む書き込み。
	beforeTransaction func(n int)
	maxSeatsHistory   []seatcapacity.Seats
}

func (s *seatControlStore) FirestoreClient() repository.DBClient { return s.client }

func (s *seatControlStore) ReadSeatControlSnapshot(ctx context.Context) (repository.SeatControlSnapshot, error) {
	s.recordDeadline(ctx)
	snapshot := s.snapshot
	if s.afterSnapshot != nil {
		s.afterSnapshot()
	}
	return snapshot, s.readErr
}

func (s *seatControlStore) ReadSeatControlSettings(ctx context.Context, tx *firestore.Transaction) (repository.SeatControlSettings, error) {
	if tx == nil {
		return repository.SeatControlSettings{}, errors.New("must be read in a transaction")
	}
	s.recordDeadline(ctx)
	return s.snapshot.SeatControlSettings, nil
}

// recordDeadline は、ctx の期限を呼ばれた順に残す。期限がなければゼロ値になる。
func (s *seatControlStore) recordDeadline(ctx context.Context) {
	deadline, _ := ctx.Deadline()
	s.deadlines = append(s.deadlines, deadline)
}

func (s *seatControlStore) UpdateDesiredSeats(_ context.Context, _ *firestore.Transaction, general, member int) error {
	s.desiredWrites++
	s.snapshot.DesiredMaxSeats, s.snapshot.DesiredMemberMaxSeats = general, member
	return nil
}

func (s *seatControlStore) UpdateMaxSeats(_ context.Context, _ *firestore.Transaction, seats int) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	s.snapshot.MaxSeats = seats
	s.maxSeatsHistory = append(s.maxSeatsHistory, s.current())
	return nil
}

func (s *seatControlStore) UpdateMemberMaxSeats(_ context.Context, _ *firestore.Transaction, seats int) error {
	s.snapshot.MemberMaxSeats = seats
	s.maxSeatsHistory = append(s.maxSeatsHistory, s.current())
	return nil
}

func (s *seatControlStore) HasSeatAbove(_ context.Context, tx *firestore.Transaction, seatID int, isMemberSeat bool) (bool, error) {
	if tx == nil {
		return false, errors.New("must be read in a transaction")
	}
	if isMemberSeat {
		return max(s.snapshot.NumMemberSeats, s.seatedMember) > seatID, nil
	}
	return max(s.snapshot.NumGeneralSeats, s.seatedGeneral) > seatID, nil
}

func (s *seatControlStore) ReadGeneralSeats(context.Context) ([]repository.SeatDoc, error) {
	if s.beforeSeatsRead != nil {
		s.beforeSeatsRead()
	}
	return seatsFromFirst(max(s.snapshot.NumGeneralSeats, s.seatedGeneral)), nil
}

func (s *seatControlStore) ReadMemberSeats(context.Context) ([]repository.SeatDoc, error) {
	if s.beforeSeatsRead != nil {
		s.beforeSeatsRead()
	}
	return seatsFromFirst(max(s.snapshot.NumMemberSeats, s.seatedMember)), nil
}

func (s *seatControlStore) current() seatcapacity.Seats {
	return seatcapacity.Seats{General: s.snapshot.MaxSeats, Member: s.snapshot.MemberMaxSeats}
}

func (s *seatControlStore) desired() seatcapacity.Seats {
	return seatcapacity.Seats{General: s.snapshot.DesiredMaxSeats, Member: s.snapshot.DesiredMemberMaxSeats}
}

// monitorSends は、モニターが希望席数を API で書いた状態にする。
func (s *seatControlStore) monitorSends(general, member int) {
	s.snapshot.DesiredMaxSeats, s.snapshot.DesiredMemberMaxSeats = general, member
}

// seatsFromFirst は、1番から順に count 人が座っている席の一覧を返す。
func seatsFromFirst(count int) []repository.SeatDoc {
	seats := make([]repository.SeatDoc, count)
	for i := range seats {
		seats[i].SeatID = i + 1
	}
	return seats
}

// newSeatControlTest は、parityTestRooms（一般席は基本10・臨時5、メンバー席は基本4・臨時2）で席数を調整する Bot を作る。
// 初めは、基本の部屋だけで誰も座っていない。モニターは止まっていて、monitorSends を呼ばない限り希望席数を書かない。
func newSeatControlTest(t *testing.T) (*BotSeatControl, *seatControlStore, *spyMessageBot) {
	t.Helper()
	ctrl := gomock.NewController(t)
	client := mock_repository.NewMockDBClient(ctrl)
	store := &seatControlStore{client: client, snapshot: repository.SeatControlSnapshot{SeatControlSettings: repository.SeatControlSettings{
		MaxSeats: 10, MemberMaxSeats: 4, DesiredMaxSeats: 10, DesiredMemberMaxSeats: 4,
		MinVacancyRate: 0.2, YoutubeMembershipEnabled: true,
	}}}
	client.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
			store.transactions++
			if store.beforeTransaction != nil {
				store.beforeTransaction(store.transactions)
			}
			return f(ctx, &firestore.Transaction{})
		},
	).AnyTimes()
	liveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	liveChatBot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	owner := &spyMessageBot{}
	app := &WorkspaceApp{Repository: store, LiveChatBot: liveChatBot, alertOwnerBot: owner}
	return &BotSeatControl{app: app, rooms: parityTestRooms}, store, owner
}

func TestNewBotSeatControl_DisabledWhenUnset(t *testing.T) {
	for _, value := range []string{"", "  "} {
		assert.Nil(t, NewBotSeatControl(&WorkspaceApp{}, value))
	}
	for _, value := range []string{"PROD", " DEV "} {
		control := NewBotSeatControl(&WorkspaceApp{}, value)
		require.NotNil(t, control)
		assert.NoError(t, control.roomsErr)
	}
}

// モニターが一度も希望席数を書かなくても、可変席では利用人数に合わせて一般席とメンバー席の両方を増減する。
func TestBotSeatControl_FollowsOccupancyWithoutMonitor(t *testing.T) {
	control, store, owner := newSeatControlTest(t)
	for _, step := range []struct {
		general, member int
		want            seatcapacity.Seats
	}{
		{8, 3, seatcapacity.Seats{General: 10, Member: 4}},
		{9, 3, seatcapacity.Seats{General: 15, Member: 4}},
		{13, 4, seatcapacity.Seats{General: 20, Member: 6}},
		{9, 6, seatcapacity.Seats{General: 15, Member: 8}},
		{2, 1, seatcapacity.Seats{General: 10, Member: 4}},
	} {
		store.snapshot.NumGeneralSeats, store.snapshot.NumMemberSeats = step.general, step.member

		control.Check(context.Background())

		assert.Equal(t, step.want, store.current(), "一般席%d人・メンバー席%d人", step.general, step.member)
		assert.Equal(t, step.want, store.desired(), "無効に戻した直後に席数が動かないよう、希望席数もそろえる")
	}
	assert.Empty(t, owner.messages)
	assert.Empty(t, owner.messagesWithError)
}

// 固定席では、利用人数によらず基本の部屋の席数にする。
func TestBotSeatControl_FixedUsesBasicSeatsWithoutMonitor(t *testing.T) {
	for _, before := range []seatcapacity.Seats{{General: 20, Member: 8}, {General: 5, Member: 2}} {
		control, store, _ := newSeatControlTest(t)
		store.snapshot.FixedMaxSeatsEnabled = true
		store.snapshot.MaxSeats, store.snapshot.MemberMaxSeats = before.General, before.Member
		store.snapshot.NumGeneralSeats, store.snapshot.NumMemberSeats = 10, 4 // 空席率を満たさない人数

		control.Check(context.Background())

		assert.Equal(t, seatcapacity.Seats{General: 10, Member: 4}, store.current())
	}
}

func TestBotSeatControl_RemovesMemberSeatsWhenMembershipDisabled(t *testing.T) {
	control, store, _ := newSeatControlTest(t)
	store.snapshot.YoutubeMembershipEnabled = false

	control.Check(context.Background())

	assert.Equal(t, seatcapacity.Seats{General: 10, Member: 0}, store.current())
}

func TestBotSeatControl_DoesNotWriteWhileNothingChanges(t *testing.T) {
	control, store, _ := newSeatControlTest(t)
	for range 5 {
		control.Check(context.Background())
	}
	assert.Zero(t, store.transactions)
	assert.Empty(t, store.maxSeatsHistory)
}

// モニターが少し古い人数で計算した希望席数を送り続けても、席数は Bot の計算から動かない。
func TestBotSeatControl_IgnoresMonitorRequests(t *testing.T) {
	control, store, owner := newSeatControlTest(t)
	store.snapshot.NumGeneralSeats, store.snapshot.NumMemberSeats = 9, 4

	for _, sent := range []struct{ General, Member int }{{10, 4}, {20, 8}, {15, 4}, {10, 6}, {20, 4}} {
		store.monitorSends(sent.General, sent.Member)
		control.Check(context.Background())
		// スナップショットを読んだ後に届いた値にも従わない。
		store.afterSnapshot = func() { store.monitorSends(sent.General, sent.Member) }
		control.Check(context.Background())
		store.afterSnapshot = nil
	}

	assert.Equal(t, []seatcapacity.Seats{{General: 15, Member: 4}, {General: 15, Member: 6}}, store.maxSeatsHistory, "最初の1回だけ変える")
	assert.Empty(t, owner.messages)
}

// 計算の後に人が増えて空席率を満たせなくなったら、席を減らさない。
// 却下の直前にモニターが書いた、部屋の定義の違いを示す値も消さず、次の確認で気づく。
func TestBotSeatControl_RejectsShrinkBelowVacancyRate(t *testing.T) {
	for _, tc := range []struct {
		name           string
		current        seatcapacity.Seats
		general        int
		member         int
		seatedGeneral  int
		seatedMember   int
		mismatchWrites seatcapacity.Seats
	}{
		{"一般席", seatcapacity.Seats{General: 15, Member: 4}, 8, 3, 9, 3, seatcapacity.Seats{General: 12, Member: 4}},
		{"メンバー席", seatcapacity.Seats{General: 10, Member: 6}, 8, 3, 8, 4, seatcapacity.Seats{General: 10, Member: 5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control, store, owner := newSeatControlTest(t)
			store.snapshot.MaxSeats, store.snapshot.MemberMaxSeats = tc.current.General, tc.current.Member
			store.snapshot.NumGeneralSeats, store.snapshot.NumMemberSeats = tc.general, tc.member
			store.seatedGeneral, store.seatedMember = tc.seatedGeneral, tc.seatedMember

			control.Check(context.Background())
			assert.Equal(t, tc.current, store.current())
			assert.Empty(t, owner.messages)

			store.beforeSeatsRead = func() { store.monitorSends(tc.mismatchWrites.General, tc.mismatchWrites.Member) }
			control.Check(context.Background())
			assert.Equal(t, tc.current, store.current())
			assert.Equal(t, tc.mismatchWrites, store.desired(), "モニターが書いた値を残す")

			store.beforeSeatsRead = nil
			control.Check(context.Background())
			assert.Equal(t, tc.current, store.current())
			require.Len(t, owner.messages, 1)
			assert.Contains(t, owner.messages[0], "部屋の定義")
		})
	}
}

// 希望席数が計算と同じでも、席数を変える前に保存された値を確かめ直す。部屋の定義の違いを示す値が割り込んだら、その値を残して席数を変えない。
func TestBotSeatControl_RechecksStoredSeatsBeforeAdjusting(t *testing.T) {
	for _, tc := range []struct {
		name     string
		current  seatcapacity.Seats
		mismatch seatcapacity.Seats
	}{
		{"一般席を減らす", seatcapacity.Seats{General: 15, Member: 4}, seatcapacity.Seats{General: 12, Member: 4}},
		{"一般席を増やす", seatcapacity.Seats{General: 5, Member: 4}, seatcapacity.Seats{General: 12, Member: 4}},
		{"メンバー席を減らす", seatcapacity.Seats{General: 10, Member: 6}, seatcapacity.Seats{General: 10, Member: 5}},
		{"メンバー席を増やす", seatcapacity.Seats{General: 10, Member: 2}, seatcapacity.Seats{General: 10, Member: 5}},
	} {
		// 1番目は席数を変える前の確認、2番目は席数の更新。
		for _, transaction := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s・%d番目のトランザクションの前", tc.name, transaction), func(t *testing.T) {
				control, store, owner := newSeatControlTest(t)
				store.snapshot.MaxSeats, store.snapshot.MemberMaxSeats = tc.current.General, tc.current.Member
				store.beforeTransaction = func(n int) {
					if n == transaction {
						store.monitorSends(tc.mismatch.General, tc.mismatch.Member)
					}
				}

				control.Check(context.Background())

				assert.Equal(t, transaction, store.transactions)
				assert.Equal(t, tc.current, store.current())
				assert.Equal(t, tc.mismatch, store.desired())
				require.Len(t, owner.messages, 1)
				assert.Contains(t, owner.messages[0], "部屋の定義")
			})
		}
	}
}

// 計算の後に設定か席数が変わったら、古い計算を捨てて何も変えない。次の確認では、新しい設定で計算した席数にする。
func TestBotSeatControl_DiscardsCalculationWhenSettingsChange(t *testing.T) {
	for _, tc := range []struct {
		name   string
		before func(snapshot *repository.SeatControlSnapshot)
		change func(snapshot *repository.SeatControlSnapshot)
		want   seatcapacity.Seats // 次の確認の後の席数
	}{
		{
			"固定から可変", // 固定なら10席へ減らすが、可変の9人には15席が要る
			func(s *repository.SeatControlSnapshot) { s.FixedMaxSeatsEnabled, s.MaxSeats = true, 15 },
			func(s *repository.SeatControlSnapshot) { s.FixedMaxSeatsEnabled = false },
			seatcapacity.Seats{General: 15, Member: 4},
		},
		{
			"可変から固定",
			func(*repository.SeatControlSnapshot) {},
			func(s *repository.SeatControlSnapshot) { s.FixedMaxSeatsEnabled = true },
			seatcapacity.Seats{General: 10, Member: 4},
		},
		{
			"メンバー機能の復帰", // 無効なら0席へ減らす
			func(s *repository.SeatControlSnapshot) { s.YoutubeMembershipEnabled = false },
			func(s *repository.SeatControlSnapshot) { s.YoutubeMembershipEnabled = true },
			seatcapacity.Seats{General: 15, Member: 4},
		},
		{
			"メンバー機能の停止",
			func(*repository.SeatControlSnapshot) {},
			func(s *repository.SeatControlSnapshot) { s.YoutubeMembershipEnabled = false },
			seatcapacity.Seats{General: 15, Member: 0},
		},
		{
			"空席率",
			func(*repository.SeatControlSnapshot) {},
			func(s *repository.SeatControlSnapshot) { s.MinVacancyRate = 0.5 },
			seatcapacity.Seats{General: 20, Member: 4},
		},
		{
			"単精度では同じになる空席率", // 8人に必要な席数が、10から11に変わる
			func(s *repository.SeatControlSnapshot) { s.NumGeneralSeats, s.MaxSeats = 8, 15 },
			func(s *repository.SeatControlSnapshot) { s.MinVacancyRate = 0.200000001 },
			seatcapacity.Seats{General: 15, Member: 4},
		},
		{
			"一般席の席数",
			func(*repository.SeatControlSnapshot) {},
			func(s *repository.SeatControlSnapshot) { s.MaxSeats = 20 },
			seatcapacity.Seats{General: 15, Member: 4},
		},
		{
			"メンバー席の席数",
			func(*repository.SeatControlSnapshot) {},
			func(s *repository.SeatControlSnapshot) { s.MemberMaxSeats = 6 },
			seatcapacity.Seats{General: 15, Member: 4},
		},
	} {
		// 0は利用人数を数えている間、1は席数を変える前の確認の直前、2は席数の更新か退室の直前。
		for _, moment := range []int{0, 1, 2} {
			t.Run(fmt.Sprintf("%s・%d", tc.name, moment), func(t *testing.T) {
				control, store, owner := newSeatControlTest(t)
				store.snapshot.NumGeneralSeats = 9
				tc.before(&store.snapshot)
				if moment == 0 {
					store.afterSnapshot = func() { tc.change(&store.snapshot) }
				}
				store.beforeTransaction = func(n int) {
					if n == moment {
						tc.change(&store.snapshot)
					}
				}

				control.Check(context.Background())
				assert.Empty(t, store.maxSeatsHistory, "古い計算で席数を変えない")

				store.afterSnapshot, store.beforeTransaction = nil, nil
				control.Check(context.Background())
				assert.Equal(t, tc.want, store.current())
				assert.Empty(t, owner.messages, "次の確認で直るので知らせない")
				assert.Empty(t, owner.messagesWithError)
			})
		}
	}
}

// 計算した希望席数が上限を超えた側は変えず、もう一方の席の調整は続ける。
func TestBotSeatControl_KeepsSeatsOverLimit(t *testing.T) {
	const overLimitPeople = seatcapacity.MaxSeats
	for _, tc := range []struct {
		name            string
		general, member int
		want            seatcapacity.Seats
	}{
		{"一般席", overLimitPeople, 4, seatcapacity.Seats{General: 10, Member: 6}},
		{"メンバー席", 9, overLimitPeople, seatcapacity.Seats{General: 15, Member: 4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control, store, owner := newSeatControlTest(t)
			store.snapshot.NumGeneralSeats, store.snapshot.NumMemberSeats = tc.general, tc.member

			control.Check(context.Background())
			control.Check(context.Background())

			assert.Equal(t, tc.want, store.current())
			require.Len(t, owner.messages, 1, "同じ理由では1回だけ知らせる")
			assert.Contains(t, owner.messages[0], "上限（1000）")
		})
	}
}

// 席数を決められない間は、席が足りなくても席数も希望席数も変えない。オーナーへは始まりと終わりに1回ずつ知らせる。
func TestBotSeatControl_HoldsSeatsWhenItCannotDecide(t *testing.T) {
	for _, tc := range []struct {
		name        string
		breakIt     func(control *BotSeatControl, store *seatControlStore)
		fixIt       func(control *BotSeatControl, store *seatControlStore)
		wantMessage string
	}{
		{
			"読み取りの失敗",
			func(_ *BotSeatControl, store *seatControlStore) { store.readErr = errors.New("synthetic") },
			func(_ *BotSeatControl, store *seatControlStore) { store.readErr = nil },
			"読み取れませんでした",
		},
		{
			"設定の欠け",
			func(_ *BotSeatControl, store *seatControlStore) {
				store.readErr = repository.ErrInvalidSeatControlConstants
			},
			func(_ *BotSeatControl, store *seatControlStore) { store.readErr = nil },
			"正しい値ではありません",
		},
		{
			"数でない空席率",
			func(_ *BotSeatControl, store *seatControlStore) { store.snapshot.MinVacancyRate = math.NaN() },
			func(_ *BotSeatControl, store *seatControlStore) { store.snapshot.MinVacancyRate = 0.2 },
			"正しい値ではありません",
		},
		{
			"無限大の空席率",
			func(_ *BotSeatControl, store *seatControlStore) { store.snapshot.MinVacancyRate = math.Inf(1) },
			func(_ *BotSeatControl, store *seatControlStore) { store.snapshot.MinVacancyRate = 0.2 },
			"正しい値ではありません",
		},
		{
			"一般席の部屋の定義の違い",
			func(_ *BotSeatControl, store *seatControlStore) { store.monitorSends(12, 4) },
			func(_ *BotSeatControl, store *seatControlStore) { store.monitorSends(15, 4) },
			"部屋の定義",
		},
		{
			"メンバー席の部屋の定義の違い",
			func(_ *BotSeatControl, store *seatControlStore) { store.monitorSends(10, 5) },
			func(_ *BotSeatControl, store *seatControlStore) { store.monitorSends(10, 6) },
			"部屋の定義",
		},
		{
			"読み取りの直後に届いた、部屋の定義の違い",
			func(_ *BotSeatControl, store *seatControlStore) {
				store.afterSnapshot = func() { store.monitorSends(12, 4) }
			},
			func(_ *BotSeatControl, store *seatControlStore) {
				store.afterSnapshot = nil
				store.monitorSends(15, 4)
			},
			"部屋の定義",
		},
		{
			"部屋構成の名前の誤り",
			func(control *BotSeatControl, _ *seatControlStore) {
				control.roomsErr = NewBotSeatControl(control.app, "synthetic-value").roomsErr
			},
			func(control *BotSeatControl, _ *seatControlStore) { control.roomsErr = nil },
			SeatControlRoomConfigEnv,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control, store, owner := newSeatControlTest(t)
			store.snapshot.NumGeneralSeats = 9
			tc.breakIt(control, store)

			for range 3 {
				control.Check(context.Background())
			}
			assert.Empty(t, store.maxSeatsHistory)
			assert.Zero(t, store.desiredWrites, "部屋の定義が違う証拠を消さない")
			notices := append([]string{}, owner.messages...)
			notices = append(notices, owner.messagesWithError...)
			require.Len(t, notices, 1)
			assert.Contains(t, notices[0], tc.wantMessage)
			assert.NotContains(t, notices[0], "synthetic-value", "設定された値は出さない")

			tc.fixIt(control, store)
			for range 2 {
				control.Check(context.Background())
			}
			assert.Equal(t, seatcapacity.Seats{General: 15, Member: 4}, store.current())
			assert.Equal(t, 2, len(owner.messages)+len(owner.messagesWithError))
			assert.Contains(t, owner.messages[len(owner.messages)-1], "元に戻りました")
		})
	}
}

// 画面だけが古い部屋の定義（基本12席）で動いていて、今の席数がそれに合っている間は、Bot が基本10席へ減らさない。
// 画面も新しくなって希望席数を送ると、減らし始める。
func TestBotSeatControl_DoesNotShrinkBelowOldMonitorRooms(t *testing.T) {
	for _, fixed := range []bool{false, true} {
		control, store, _ := newSeatControlTest(t)
		store.snapshot.FixedMaxSeatsEnabled = fixed
		store.snapshot.MaxSeats = 12
		store.monitorSends(12, 4)

		control.Check(context.Background())
		assert.Equal(t, 12, store.snapshot.MaxSeats)

		store.monitorSends(10, 4)
		control.Check(context.Background())
		assert.Equal(t, 10, store.snapshot.MaxSeats)
	}
}

// Firestore が応答しないとき、希望席数を決めるまでの全体を1つの期限で打ち切る。人を動かす調整は、途中で打ち切らない。
func TestBotSeatControl_SharesDeadlineUntilDecision(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		control, store, _ := newSeatControlTest(t)
		store.snapshot.NumGeneralSeats = 9
		store.afterSnapshot = func() { time.Sleep(5 * time.Second) }
		want := time.Now().Add(botSeatControlDecisionTimeout)

		control.Check(context.Background())

		require.Equal(t, 15, store.snapshot.MaxSeats)
		// 順に、計算のための読み取り、席数を変える前の確認、席数の更新
		assert.Equal(t, []time.Time{want, want, {}}, store.deadlines)
	})
}

// 席数の更新に失敗したら知らせ、次の回でやり直す。元に戻ったと知らせるのは、席数を変えられた後だけにする。
func TestBotSeatControl_RetriesFailedAdjustment(t *testing.T) {
	control, store, owner := newSeatControlTest(t)
	store.snapshot.NumGeneralSeats, store.readErr = 9, errors.New("synthetic")
	control.Check(context.Background())
	require.Len(t, owner.messagesWithError, 1)

	store.readErr, store.updateErr = nil, errors.New("synthetic")
	for range 3 {
		control.Check(context.Background())
	}
	assert.Equal(t, 10, store.snapshot.MaxSeats)
	require.Len(t, owner.messagesWithError, 2, "続く失敗は繰り返し知らせない")
	assert.Contains(t, owner.messagesWithError[1], "席数の調整に失敗しました")
	assert.Empty(t, owner.messages)

	store.updateErr = nil
	control.Check(context.Background())
	assert.Equal(t, 15, store.snapshot.MaxSeats)
	assert.Equal(t, []string{"席数の自動調整が元に戻りました。"}, owner.messages)
}

// 最初の通知を見落としても気づけるよう、同じ理由が続く間は1時間ごとに知らせ直す。
func TestBotSeatControl_RemindsOwnerHourly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		control, store, owner := newSeatControlTest(t)
		store.monitorSends(12, 4)
		for range 150 { // 1分ごとに2時間半
			control.Check(context.Background())
			time.Sleep(time.Minute)
		}
		require.Len(t, owner.messages, 3)
		assert.NotContains(t, owner.messages[0], "続いています")
		assert.Contains(t, owner.messages[1], "続いています")
	})
}

// 元に戻った知らせを送れなかったら、1時間後に送り直す。送れたら、それ以上は送らない。
func TestBotSeatControl_ResendsUndeliveredRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		control, store, owner := newSeatControlTest(t)
		store.monitorSends(12, 4)
		control.Check(context.Background())
		require.Len(t, owner.messages, 1)

		delivery := &failingOwnerBot{spyMessageBot: owner, failing: true}
		control.app.alertOwnerBot = delivery
		store.monitorSends(10, 4)
		for range 59 {
			control.Check(context.Background())
			time.Sleep(time.Minute)
		}
		assert.Equal(t, 1, delivery.attempts, "送れない間も、確認のたびには送らない")

		delivery.failing = false
		for range 120 {
			control.Check(context.Background())
			time.Sleep(time.Minute)
		}
		assert.Equal(t, 2, delivery.attempts)
		assert.Equal(t, "席数の自動調整が元に戻りました。", owner.messages[len(owner.messages)-1])
	})
}

// failingOwnerBot は、failing の間、オーナーへの送信に失敗する。
type failingOwnerBot struct {
	*spyMessageBot
	failing  bool
	attempts int
}

func (b *failingOwnerBot) SendMessage(ctx context.Context, message string) error {
	b.attempts++
	if b.failing {
		return errors.New("synthetic")
	}
	return b.spyMessageBot.SendMessage(ctx, message)
}

// 実際の部屋の定義で、接続先と違う環境の部屋構成を指定しても、席数を変えない。
func TestBotSeatControl_DetectsRoomConfigOfAnotherEnvironment(t *testing.T) {
	for actual, configured := range map[string]string{"PROD": "DEV", "DEV": "PROD"} {
		control, store, owner := newSeatControlTest(t)
		control.rooms = NewBotSeatControl(control.app, configured).rooms
		rooms, err := seatcapacity.LoadRoomConfig(actual)
		require.NoError(t, err)
		store.snapshot.MaxSeats, store.snapshot.MemberMaxSeats = rooms.General.BasicSeats, rooms.Member.BasicSeats
		store.monitorSends(rooms.General.BasicSeats, rooms.Member.BasicSeats)

		control.Check(context.Background())

		assert.Empty(t, store.maxSeatsHistory, "%s に %s を指定", actual, configured)
		assert.Len(t, owner.messages, 1)
	}
}
