package workspaceapp

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"app.modules/core/i18n"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
)

// このファイルは formal-spec/fsl/specs/seat_allocation.fsl の REQ-ALLOC-001〜005 を、実際のコマンドの処理で確かめる。
// 仕様で起こり得る10個の状態のすべてから、コマンドを1つ実行する。席はメモリ上の Repository（worktimeStore）に置くので、
// 同時の操作の競合は確かめない（統合テストの対象）。

// allocState は仕様の状態 {member_user_seat, general_user_seat}。0は退室中、1〜2は一般席、3はメンバー席。
type allocState [2]int

const (
	allocMember  = 0
	allocGeneral = 1
)

var allocUserIDs = [2]string{"synthetic-member", "synthetic-general"}

// allocSeats は、仕様の action がその利用者に認める席（AnySeat / GeneralSeat）。
var allocSeats = [2][]int{{1, 2, 3}, {1, 2}}

func allocSeatKey(seat int) worktimeSeatKey {
	if seat == 3 {
		return worktimeSeatKey{isMember: true, seatID: 1}
	}
	return worktimeSeatKey{seatID: seat}
}

type allocSimulation struct{ *worktimeSimulation }

// as は、利用者としてコマンドを実行する。
func (s allocSimulation) as(user int, command func(ctx context.Context) error) {
	s.t.Helper()
	s.app.SetProcessedUser(allocUserIDs[user], "利用者", "", false, false, user == allocMember)
	require.NoError(s.t, command(context.Background()))
}

// in は、席番号を指定した入室・移動を行う。
func (s allocSimulation) in(user, seat int) {
	s.t.Helper()
	key := allocSeatKey(seat)
	s.as(user, func(ctx context.Context) error {
		return s.app.In(ctx, &utils.InOption{IsSeatIDSet: true, SeatID: key.seatID, IsMemberSeat: key.isMember, MinWorkOrderOption: &utils.MinWorkOrderOption{}})
	})
}

// inWithoutSeat は、席番号を指定しない入室を行う。
func (s allocSimulation) inWithoutSeat(user int, isMemberSeat bool) {
	s.t.Helper()
	s.as(user, func(ctx context.Context) error {
		return s.app.In(ctx, &utils.InOption{IsMemberSeat: isMemberSeat, MinWorkOrderOption: &utils.MinWorkOrderOption{}})
	})
}

// requireState は、使われている席と座っている人が、仕様の状態とちょうど一致することを確かめる。
func (s allocSimulation) requireState(want allocState) {
	s.t.Helper()
	wantSeats, gotSeats := map[worktimeSeatKey]string{}, map[worktimeSeatKey]string{}
	for user, seat := range want {
		if seat != 0 {
			wantSeats[allocSeatKey(seat)] = allocUserIDs[user]
		}
	}
	for isMember, seats := range s.store.data.seats {
		for id, seat := range seats {
			gotSeats[worktimeSeatKey{isMember, id}] = seat.UserID
		}
	}
	require.Equal(s.t, wantSeats, gotSeats)
	require.Empty(s.t, s.alerts.messages)
}

// requireUnchanged は、仕様が許さない操作で、席も利用者の記録も変わらないことを確かめる。
func (s allocSimulation) requireUnchanged(operation func()) {
	s.t.Helper()
	before := s.store.data.clone()
	operation()
	require.Equal(s.t, before, s.store.data)
}

// forEachAllocState は、仕様で起こり得る状態と利用者の組ごとに test を呼ぶ。
func forEachAllocState(t *testing.T, test func(s allocSimulation, state allocState, user int)) {
	t.Helper()
	require.NoError(t, i18n.LoadLocaleFolderFS())
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	t.Cleanup(func() { slog.SetDefault(logger) })
	for member := range 4 {
		for general := range 3 {
			if member != 0 && member == general {
				continue // NoSeatSharedByTwoUsers
			}
			state := allocState{member, general}
			for user, name := range []string{"member", "general"} {
				t.Run(fmt.Sprintf("%v/%s", state, name), func(t *testing.T) {
					start := time.Date(2026, 1, 5, 12, 0, 0, 0, timeutil.JapanLocation())
					s := allocSimulation{newWorktimeSimulation(t, start)}
					s.store.constants.MaxSeats, s.store.constants.MemberMaxSeats = 2, 1
					s.app.Configs.Constants = s.store.constants
					for _, id := range allocUserIDs {
						s.store.data.users[id] = repository.UserDoc{RegistrationDate: start}
					}
					for u, seat := range state {
						if seat != 0 {
							s.in(u, seat)
						}
					}
					s.requireState(state)
					s.now = s.now.Add(10 * time.Minute)
					test(s, state, user)
				})
			}
		}
	}
}

// REQ-ALLOC-001: 入室先の座席は空席でなければならない。
func TestSeatAllocationSpec_001_OccupiedSeatIsRejected(t *testing.T) {
	forEachAllocState(t, func(s allocSimulation, state allocState, user int) {
		for _, seat := range allocSeats[user] {
			if seat == state[1-user] {
				s.requireUnchanged(func() { s.in(user, seat) })
			}
		}
	})
}

// REQ-ALLOC-002: 非メンバーはメンバー席を利用できない。
func TestSeatAllocationSpec_002_NonMemberCannotUseMemberSeat(t *testing.T) {
	forEachAllocState(t, func(s allocSimulation, _ allocState, user int) {
		if user == allocGeneral {
			s.requireUnchanged(func() { s.in(user, 3) })
			s.requireUnchanged(func() { s.inWithoutSeat(user, true) })
		}
	})
}

// REQ-ALLOC-003: 入室は現在どの座席にも座っていないユーザーだけが行える。
func TestSeatAllocationSpec_003_OnlyUnseatedUserEnters(t *testing.T) {
	forEachAllocState(t, func(s allocSimulation, state allocState, user int) {
		if state[user] != 0 {
			s.requireUnchanged(func() { s.inWithoutSeat(user, state[user] == 3) })
			return
		}
		initial := s.store.data.clone()
		for _, seat := range allocSeats[user] {
			if seat != state[1-user] {
				s.store.data = initial.clone()
				s.in(user, seat)
				next := state
				next[user] = seat
				s.requireState(next)
			}
		}
	})
}

// REQ-ALLOC-004: 席移動は入室中の別座席への移動だけを許可する。
func TestSeatAllocationSpec_004_OnlySeatedUserMovesToAnotherSeat(t *testing.T) {
	forEachAllocState(t, func(s allocSimulation, state allocState, user int) {
		if state[user] == 0 {
			move := systemSeatMove{isTarget: func(repository.SeatDoc, bool) bool { return true }, announce: func() {}, maxSeatID: math.MaxInt}
			s.requireUnchanged(func() {
				s.as(user, func(ctx context.Context) error { return s.app.moveSeatBySystem(ctx, false, move) })
			})
			return
		}
		s.requireUnchanged(func() { s.in(user, state[user]) })
		initial := s.store.data.clone()
		for _, seat := range allocSeats[user] {
			if seat != state[user] && seat != state[1-user] {
				s.store.data = initial.clone()
				s.in(user, seat)
				next := state
				next[user] = seat
				s.requireState(next)
			}
		}
	})
}

// REQ-ALLOC-005: 退室は入室中のユーザーだけが行える。
func TestSeatAllocationSpec_005_OnlySeatedUserExits(t *testing.T) {
	forEachAllocState(t, func(s allocSimulation, state allocState, user int) {
		if state[user] != 0 {
			s.as(user, s.app.Out)
			state[user] = 0
			s.requireState(state)
		}
		s.requireUnchanged(func() { s.as(user, s.app.Out) })
	})
}
