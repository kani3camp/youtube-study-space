//go:build integration

package workspaceapp

import (
	"context"
	"fmt"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
	"app.modules/core/seatcapacity"
)

// lateMonitorRepository は、Bot がスナップショットを読んだ直後に、モニターの希望席数の書き込みを差し込む。
type lateMonitorRepository struct {
	repository.Repository
	general, member int
}

func (r *lateMonitorRepository) ReadSeatControlSnapshot(ctx context.Context) (repository.SeatControlSnapshot, error) {
	snapshot, err := r.Repository.ReadSeatControlSnapshot(ctx)
	if err != nil {
		return snapshot, err
	}
	return snapshot, r.UpdateDesiredSeats(ctx, nil, r.general, r.member)
}

// newBotSeatControlRoom は、一般席もメンバー席も4席の状態から、基本の部屋が2席・臨時の部屋が2席ずつの部屋構成で動かす Bot を作る。
// 一般席の1番と3番、メンバー席の1番に人が座っている。モニターは動いていない。
func newBotSeatControlRoom(t *testing.T, updates ...firestore.Update) (*chatRoom, *BotSeatControl, *spyMessageBot) {
	t.Helper()
	r := newChatRoom(t)
	r.enterTargets()
	require.NoError(t, r.repo.UpdateDesiredSeats(context.Background(), nil, 4, 4))
	if len(updates) > 0 {
		_, err := r.repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Update(context.Background(), updates)
		require.NoError(t, err)
	}
	owner := &spyMessageBot{}
	r.app.alertOwnerBot = owner
	capacity := seatcapacity.SeatTypeCapacity{BasicSeats: 2, TemporaryRoomSeats: []int{2}}
	return r, &BotSeatControl{app: r.app, rooms: seatcapacity.RoomConfig{General: capacity, Member: capacity}}, owner
}

func (r *chatRoom) requireSeatCounts(wantMax, wantDesired seatcapacity.Seats) {
	r.t.Helper()
	constants, err := r.repo.ReadSystemConstantsConfig(context.Background(), nil)
	require.NoError(r.t, err)
	assert.Equal(r.t, wantMax, seatcapacity.Seats{General: constants.MaxSeats, Member: constants.MemberMaxSeats})
	assert.Equal(r.t, wantDesired, seatcapacity.Seats{General: constants.DesiredMaxSeats, Member: constants.DesiredMemberMaxSeats})
}

// 可変席では、なくなる席の人を残る席へ移してから減らし、人が増えたら席を足す。
func TestBotSeatControlMovesUsersOnVariableShrinkAndGrowsAgain(t *testing.T) {
	r, control, owner := newBotSeatControlRoom(t)

	control.Check(context.Background())

	r.requireSeatCounts(seatcapacity.Seats{General: 2, Member: 2}, seatcapacity.Seats{General: 2, Member: 2})
	assert.Contains(t, r.seatOf(chatGeneral), "1番 ")
	assert.Contains(t, r.seatOf(chatModerator), "2番 ")
	assert.Contains(t, r.seatOf(chatModerator), "「司会の作業」")
	assert.Contains(t, r.seatOf(chatMember), "1番 ")

	createSeat(t, r.repo.FirestoreControllerImplements, longSittingSeat(r.now, 3), false)
	control.Check(context.Background())

	r.requireSeatCounts(seatcapacity.Seats{General: 4, Member: 2}, seatcapacity.Seats{General: 4, Member: 2})
	assert.Empty(t, owner.messages)
	assert.Empty(t, owner.messagesWithError)
}

// 固定席では、基本の部屋の席数まで減らし、なくなる席の人だけを退室させる。
func TestBotSeatControlExitsOnlyUsersBeyondBasicSeatsWhenFixed(t *testing.T) {
	r, control, owner := newBotSeatControlRoom(t, firestore.Update{Path: "fixed-max-seats-enabled", Value: true})
	generalSeat, memberSeat := r.seatOf(chatGeneral), r.seatOf(chatMember)

	control.Check(context.Background())

	r.requireSeatCounts(seatcapacity.Seats{General: 2, Member: 2}, seatcapacity.Seats{General: 2, Member: 2})
	assert.Empty(t, r.seatOf(chatModerator))
	assert.Equal(t, generalSeat, r.seatOf(chatGeneral))
	assert.Equal(t, memberSeat, r.seatOf(chatMember))
	assert.Empty(t, owner.messagesWithError)
}

// 移動や退室を進めている間に設定が変わったら、そこで止め、残りの人も席数も動かさない。エラーの返信もしない。
func TestBotSeatControlStopsWhenSettingsChangeWhileMovingUsers(t *testing.T) {
	fixed := func(enabled bool) firestore.Update {
		return firestore.Update{Path: "fixed-max-seats-enabled", Value: enabled}
	}
	membership := func(enabled bool) firestore.Update {
		return firestore.Update{Path: "youtube-membership-enabled", Value: enabled}
	}
	for _, tc := range []struct {
		name   string
		before []firestore.Update
		change firestore.Update
		// transaction は、変更を割り込ませるトランザクションの順番。1番目は席数を変える前の確認、2番目からが移動・退室・席数の更新。
		transaction int
		leaves      int                // 変更の前に退室が済んでいる人数
		wantMax     seatcapacity.Seats // 変更の前に済んだ更新だけが残る
	}{
		{"可変から固定、移動の前", nil, fixed(true), 2, 0, seatcapacity.Seats{General: 4, Member: 4}},
		{"固定から可変、1人目の退室の前", []firestore.Update{fixed(true)}, fixed(false), 2, 0, seatcapacity.Seats{General: 4, Member: 4}},
		{"固定から可変、2人目の退室の前", []firestore.Update{fixed(true)}, fixed(false), 3, 1, seatcapacity.Seats{General: 4, Member: 4}},
		{"固定から可変、席数の更新の前", []firestore.Update{fixed(true)}, fixed(false), 4, 2, seatcapacity.Seats{General: 4, Member: 4}},
		{"メンバー機能の復帰、メンバーの退室の前", []firestore.Update{fixed(true), membership(false)}, membership(true), 5, 2, seatcapacity.Seats{General: 2, Member: 4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, control, owner := newBotSeatControlRoom(t, tc.before...)
			if len(tc.before) > 0 {
				createSeat(t, r.repo.FirestoreControllerImplements, longSittingSeat(r.now, 4), false)
				require.NoError(t, r.repo.CreateUser(context.Background(), nil, longSittingSeat(r.now, 4).UserID, repository.UserDoc{IsContinuousActive: true}))
			}
			config := r.repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName)
			countSeats := func() int {
				general, err := r.repo.ReadGeneralSeats(context.Background())
				require.NoError(t, err)
				return len(general)
			}
			seated, memberSeat, moderatorSeat := countSeats(), r.seatOf(chatMember), r.seatOf(chatModerator)
			transactions := 0
			r.repo.beforeAttempt = func(attempt int) {
				if attempt != 1 {
					return
				}
				transactions++
				if transactions == tc.transaction {
					_, err := config.Update(context.Background(), []firestore.Update{tc.change})
					assert.NoError(t, err)
				}
			}

			control.Check(context.Background())

			require.Equal(t, tc.transaction, transactions, "変更に気づいた時点で止まる")
			constants, err := r.repo.ReadSystemConstantsConfig(context.Background(), nil)
			require.NoError(t, err)
			assert.Equal(t, tc.wantMax, seatcapacity.Seats{General: constants.MaxSeats, Member: constants.MemberMaxSeats})
			assert.Equal(t, seated-tc.leaves, countSeats())
			assert.Equal(t, memberSeat, r.seatOf(chatMember))
			if tc.leaves == 0 {
				assert.Equal(t, moderatorSeat, r.seatOf(chatModerator))
			}
			for _, message := range r.chat.Messages() {
				assert.NotContains(t, message, "エラー")
			}
			assert.Empty(t, owner.messages)
			assert.Empty(t, owner.messagesWithError)
		})
	}
}

// 調整のどの段階で設定の項目が欠けるか型が変わっても、0 や false とみなさず、そこで止めて知らせる。直すと続きから調整する。
func TestBotSeatControlStopsWhenSettingIsMissing(t *testing.T) {
	ctx := context.Background()
	for _, stage := range []struct {
		name        string
		fixed       bool
		transaction int // 項目が欠けるのは、何番目のトランザクションの直前か
	}{
		{"希望席数の保存", false, 1},
		{"移動", false, 2},
		{"移動の後の一般席の更新", false, 3},
		{"メンバー席の更新", false, 4},
		{"退室", true, 2},
		{"退室の後の一般席の更新", true, 3},
	} {
		for _, broken := range []firestore.Update{
			{Path: "max-seats", Value: firestore.Delete},
			{Path: "member-max-seats", Value: firestore.Delete},
			{Path: "desired-max-seats", Value: firestore.Delete},
			{Path: "desired-member-max-seats", Value: firestore.Delete},
			{Path: "min-vacancy-rate", Value: firestore.Delete},
			{Path: "youtube-membership-enabled", Value: firestore.Delete},
			{Path: "fixed-max-seats-enabled", Value: firestore.Delete},
			{Path: "desired-member-max-seats", Value: "2"},
		} {
			t.Run(fmt.Sprintf("%s・%s=%v", stage.name, broken.Path, broken.Value), func(t *testing.T) {
				r, control, owner := newBotSeatControlRoom(t, firestore.Update{Path: "fixed-max-seats-enabled", Value: stage.fixed})
				config := r.repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName)
				readConfig := func() map[string]any {
					doc, err := config.Get(ctx)
					require.NoError(t, err)
					return doc.Data()
				}
				var original any
				var configAtBreak map[string]any
				var seatsAtBreak [2]string
				transactions := 0
				r.repo.beforeAttempt = func(attempt int) {
					if attempt != 1 {
						return
					}
					if transactions++; transactions != stage.transaction {
						return
					}
					original = readConfig()[broken.Path]
					_, err := config.Update(ctx, []firestore.Update{broken})
					require.NoError(t, err)
					configAtBreak = readConfig()
					seatsAtBreak = [2]string{r.seatOf(chatModerator), r.seatOf(chatMember)}
				}

				control.Check(ctx)

				require.Equal(t, stage.transaction, transactions, "気づいた時点で止まる")
				assert.Equal(t, configAtBreak, readConfig(), "欠けた項目を含めて、何も書かない")
				assert.Equal(t, seatsAtBreak, [2]string{r.seatOf(chatModerator), r.seatOf(chatMember)})
				require.Len(t, owner.messagesWithError, 1)
				assert.Contains(t, owner.messagesWithError[0], "正しい値ではありません")
				require.ErrorIs(t, owner.errors[0], repository.ErrInvalidSeatControlConstants)
				for _, message := range r.chat.Messages() {
					assert.NotContains(t, message, "エラー")
				}

				_, err := config.Update(ctx, []firestore.Update{{Path: broken.Path, Value: original}})
				require.NoError(t, err)
				control.Check(ctx)
				r.requireSeatCounts(seatcapacity.Seats{General: 2, Member: 2}, seatcapacity.Seats{General: 2, Member: 2})
				assert.Equal(t, []string{"席数の自動調整が元に戻りました。"}, owner.messages)
			})
		}
	}
}

// 固定席で席を減らす途中に、対象の人が残る席へ移っていたか退室していたら、その人には何もせず返信もしない。
func TestBotSeatControlDoesNotExitUserWhoLeftRemovedSeat(t *testing.T) {
	for _, message := range []string{"!2", "!out"} {
		t.Run(message, func(t *testing.T) {
			r, control, _ := newBotSeatControlRoom(t, firestore.Update{Path: "fixed-max-seats-enabled", Value: true})
			transactions, acted := 0, false
			var seat string
			var messages int
			r.repo.beforeAttempt = func(attempt int) {
				if attempt != 1 || acted {
					return
				}
				if transactions++; transactions != 2 {
					return
				}
				acted = true
				user := newRaceApp(r.repo.FirestoreControllerImplements, r.app.Configs.Constants, func() time.Time { return r.now })
				assert.NoError(t, user.ProcessMessage(context.Background(), NGWordConfig{}, message, chatModerator.id, chatModerator.name, "https://example.com/"+chatModerator.id, true, false, false))
				seat = r.seatOf(chatModerator)
				messages = len(r.chat.Messages())
			}

			control.Check(context.Background())

			require.True(t, acted)
			assert.Equal(t, seat, r.seatOf(chatModerator))
			for _, posted := range r.chat.Messages()[messages:] {
				assert.NotContains(t, posted, chatModerator.name)
			}
			r.requireSeatCounts(seatcapacity.Seats{General: 2, Member: 2}, seatcapacity.Seats{General: 2, Member: 2})
		})
	}
}

// Bot が計算している間にモニターが書き込んでも、席数は Bot の計算に従う。
// ただし、部屋の定義が違うと分かる値なら、その値を残して席数を変えない。
func TestBotSeatControlChecksMonitorWriteMadeDuringDecision(t *testing.T) {
	t.Run("同じ部屋の定義", func(t *testing.T) {
		r, control, owner := newBotSeatControlRoom(t)
		r.app.Repository = &lateMonitorRepository{Repository: r.repo, general: 6, member: 4}

		control.Check(context.Background())

		r.requireSeatCounts(seatcapacity.Seats{General: 2, Member: 2}, seatcapacity.Seats{General: 2, Member: 2})
		assert.Empty(t, owner.messages)
	})
	t.Run("違う部屋の定義", func(t *testing.T) {
		r, control, owner := newBotSeatControlRoom(t)
		r.app.Repository = &lateMonitorRepository{Repository: r.repo, general: 3, member: 4}
		moderatorSeat := r.seatOf(chatModerator)

		control.Check(context.Background())

		r.requireSeatCounts(seatcapacity.Seats{General: 4, Member: 4}, seatcapacity.Seats{General: 3, Member: 4})
		assert.Equal(t, moderatorSeat, r.seatOf(chatModerator))
		require.Len(t, owner.messages, 1)
		assert.Contains(t, owner.messages[0], "部屋の定義")
	})
}
