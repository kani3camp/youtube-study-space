//go:build integration

package workspaceapp

import (
	"context"
	"testing"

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
