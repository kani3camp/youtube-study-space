package workspaceapp

import (
	"context"
	"errors"
	"testing"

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
	readHasDeadline bool
	afterSnapshot   func() // スナップショットを読んだ直後に割り込む、モニターなどの書き込み
	seatedGeneral   int    // 調整のときに実際に座っている人数。0 ならスナップショットの人数と同じ
	desiredWrites   int
	maxSeatsHistory []seatcapacity.Seats
}

func (s *seatControlStore) FirestoreClient() repository.DBClient { return s.client }

func (s *seatControlStore) ReadSeatControlSnapshot(ctx context.Context) (repository.SeatControlSnapshot, error) {
	_, s.readHasDeadline = ctx.Deadline()
	snapshot := s.snapshot
	if s.afterSnapshot != nil {
		s.afterSnapshot()
	}
	return snapshot, s.readErr
}

func (s *seatControlStore) ReadSystemConstantsConfig(context.Context, *firestore.Transaction) (repository.ConstantsConfigDoc, error) {
	return repository.ConstantsConfigDoc{
		MaxSeats: s.snapshot.MaxSeats, MemberMaxSeats: s.snapshot.MemberMaxSeats,
		DesiredMaxSeats: s.snapshot.DesiredMaxSeats, DesiredMemberMaxSeats: s.snapshot.DesiredMemberMaxSeats,
	}, nil
}

func (s *seatControlStore) UpdateDesiredSeats(_ context.Context, _ *firestore.Transaction, general, member int) error {
	s.desiredWrites++
	s.snapshot.DesiredMaxSeats, s.snapshot.DesiredMemberMaxSeats = general, member
	return nil
}

func (s *seatControlStore) UpdateDesiredMaxSeats(_ context.Context, _ *firestore.Transaction, seats int) error {
	s.snapshot.DesiredMaxSeats = seats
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

func (s *seatControlStore) ReadGeneralSeats(context.Context) ([]repository.SeatDoc, error) {
	return seatsFromFirst(max(s.snapshot.NumGeneralSeats, s.seatedGeneral)), nil
}

func (s *seatControlStore) ReadMemberSeats(context.Context) ([]repository.SeatDoc, error) {
	return seatsFromFirst(s.snapshot.NumMemberSeats), nil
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
	client.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
			return f(ctx, &firestore.Transaction{})
		},
	).AnyTimes()
	liveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	liveChatBot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	store := &seatControlStore{client: client, snapshot: repository.SeatControlSnapshot{
		MaxSeats: 10, MemberMaxSeats: 4, DesiredMaxSeats: 10, DesiredMemberMaxSeats: 4,
		MinVacancyRate: 0.2, YoutubeMembershipEnabled: true,
	}}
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
	assert.Zero(t, store.desiredWrites)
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

// 計算の後に人が増えて空席率を満たせなくなったら、席を減らさず、希望席数を現在の席数に戻す。
func TestBotSeatControl_RejectsShrinkBelowVacancyRate(t *testing.T) {
	control, store, owner := newSeatControlTest(t)
	store.snapshot.MaxSeats, store.snapshot.DesiredMaxSeats = 15, 15
	store.snapshot.NumGeneralSeats, store.seatedGeneral = 8, 9

	control.Check(context.Background())

	assert.Equal(t, seatcapacity.Seats{General: 15, Member: 4}, store.current())
	assert.Equal(t, seatcapacity.Seats{General: 15, Member: 4}, store.desired())
	assert.Empty(t, owner.messages)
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
			"型が合いません",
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

// Firestore が応答しないとき、チャットの処理を止め続けない。
func TestBotSeatControl_LimitsWaitForFirestore(t *testing.T) {
	control, store, _ := newSeatControlTest(t)
	control.Check(context.Background())
	assert.True(t, store.readHasDeadline)
}

// 席数の更新に失敗したら知らせ、次の回でやり直す。
func TestBotSeatControl_RetriesFailedAdjustment(t *testing.T) {
	control, store, owner := newSeatControlTest(t)
	store.snapshot.NumGeneralSeats, store.updateErr = 9, errors.New("synthetic")

	control.Check(context.Background())
	assert.Equal(t, 10, store.snapshot.MaxSeats)
	assert.Equal(t, []string{"席数の調整に失敗しました"}, owner.messagesWithError)

	store.updateErr = nil
	control.Check(context.Background())
	assert.Equal(t, 15, store.snapshot.MaxSeats)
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
