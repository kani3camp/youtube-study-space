//go:build integration

package workspaceapp

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
)

// 休憩できるまでの時間は、席の移動をまたいで、続けて作業した時間で数える。入室と再開の直後は休憩できない。
// テストの設定では、作業を始めてから10分間は休憩できない。
func TestProcessMessageBreakCountsWorkAcrossSeatMoves(t *testing.T) {
	const (
		started    = "@メンバー席の人 さんが休憩します☕"
		notYetHead = "@メンバー席の人 さん、作業を始めてから10分間は休憩できません⚠️ 現在"
	)
	type step struct {
		atMin   int
		message string // 空なら、長時間の制限による移動を動かす
	}
	for _, tc := range []struct {
		name  string
		steps []step
		at    int // !break を送る時刻（分）
		want  string
	}{
		{"移動の直後", []step{{0, "!3 数学 min 300"}, {30, "!2"}}, 31, started},
		{"続けて2回移動", []step{{0, "!3 数学 min 300"}, {30, "!2"}, {31, "!1"}}, 32, started},
		{"メンバー席へ移動", []step{{0, "!3 数学 min 300"}, {30, "/1"}}, 31, started},
		{"移動の前後で作業名を変更", []step{{0, "!3 数学 min 300"}, {25, "!change 英語"}, {30, "!2 国語"}, {31, "!change 理科"}}, 32, started},
		{"長時間の制限による移動の直後", []step{{0, "!3 数学 min 300"}, {160, ""}}, 161, started},
		{"移動をまたいでちょうど10分", []step{{0, "!3 数学 min 300"}, {6, "!2"}}, 10, started},
		{"移動をまたいでも10分に満たない", []step{{0, "!3 数学 min 300"}, {6, "!2"}}, 9, notYetHead + "9分作業中です"},
		{"入室の直後", []step{{0, "!3 数学 min 300"}}, 5, notYetHead + "5分作業中です"},
		{"退室して入り直した直後", []step{{0, "!3 数学 min 300"}, {30, "!out"}, {31, "!2"}}, 33, notYetHead + "2分作業中です"},
		{"再開の直後", []step{{0, "!3 数学 min 300"}, {30, "!break"}, {35, "!resume"}}, 37, notYetHead + "2分作業中です"},
		{"再開の直後に移動", []step{{0, "!3 数学 min 300"}, {30, "!break"}, {35, "!resume"}, {37, "!2"}}, 38, notYetHead + "3分作業中です"},
		{"休憩中に移動して再開した直後", []step{{0, "!3 数学 min 300"}, {30, "!break"}, {33, "!2"}, {35, "!resume"}}, 37, notYetHead + "2分作業中です"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newChatRoom(t)
			start := r.now
			at := func(minutes int) { r.now = start.Add(time.Duration(minutes) * time.Minute) }
			for _, s := range tc.steps {
				at(s.atMin)
				if s.message != "" {
					r.mustSay(chatMember, s.message)
					continue
				}
				before := r.seatOf(chatMember)
				require.NoError(t, r.app.CheckLongTimeSitting(context.Background(), false))
				require.NotEqual(t, before, r.seatOf(chatMember), "前提: 移動した")
			}

			at(tc.at)
			reply := r.mustSay(chatMember, "!break")

			assert.Contains(t, reply, tc.want)
			seats := seatsOfUser(t, r.repo.FirestoreControllerImplements, chatMember.id)
			require.Len(t, seats, 1)
			wantState := repository.WorkState
			if tc.want == started {
				wantState = repository.BreakState
			}
			assert.Equal(t, wantState, seats[0].State)
		})
	}
}

// 自動退室側の時計が進んでいて、入り直しの時刻が退室の時刻まで補正されても、入室の直後は休憩できない。
// 作業時間と区間の記録にも、重なりや逆転が残らない。
func TestProcessMessageBreakAfterReentryAtRecordedExitTime(t *testing.T) {
	r := newChatRoom(t)
	start := r.now
	r.mustSay(chatMember, "!3 数学 min 30")
	exitedAt := start.Add(30*time.Minute + time.Second)
	r.now = exitedAt // 自動退室側の時計は、Bot より1秒進んでいる
	require.NoError(t, r.app.OrganizeDB(context.Background(), false))
	require.Empty(t, r.seatOf(chatMember))

	r.now = exitedAt.Add(-time.Second)
	r.mustSay(chatMember, "!2 英語")
	r.now = exitedAt.Add(time.Minute)
	reply := r.mustSay(chatMember, "!break")

	assert.Contains(t, reply, "さん、作業を始めてから10分間は休憩できません")
	r.now = exitedAt.Add(20 * time.Minute)
	r.mustSay(chatMember, "!out")
	requireOrderedSegments(t, r, []int{30*60 + 1, 20 * 60})
	assert.Equal(t, 50*60+1, r.user(chatMember).TotalStudySec)
}

// 休憩の開始と再開が同じ時刻でも、再開の後に席を移った直後は休憩できない。
func TestProcessMessageBreakAfterResumeAtSameInstantAndMove(t *testing.T) {
	for _, movedAfter := range []time.Duration{0, 2 * time.Minute} {
		t.Run("再開から移動まで "+movedAfter.String(), func(t *testing.T) {
			r := newChatRoom(t)
			start := r.now
			r.mustSay(chatMember, "!3 数学 min 300")
			r.now = start.Add(30 * time.Minute)
			r.mustSay(chatMember, "!break")
			r.mustSay(chatMember, "!resume")
			r.now = r.now.Add(movedAfter)
			r.mustSay(chatMember, "!2")
			r.now = r.now.Add(time.Minute)
			reply := r.mustSay(chatMember, "!break")

			assert.Contains(t, reply, "さん、作業を始めてから10分間は休憩できません")
			r.now = start.Add(50 * time.Minute)
			r.mustSay(chatMember, "!out")
			assert.Equal(t, 50*60, r.user(chatMember).TotalStudySec)
		})
	}
}

// 判断に使う区間が上限を超えて多いときは、続けて作業していたとみなさず、移動からの時間で判断する。
func TestProcessMessageBreakTreatsTruncatedHistoryAsNotContinuous(t *testing.T) {
	r := newChatRoom(t)
	start := r.now
	r.mustSay(chatMember, "!3 数学 min 300")
	r.now = start.Add(30 * time.Minute)
	r.mustSay(chatMember, "!2")
	for i := range maxSegmentsForBreakInterval {
		endedAt := r.now.Add(-time.Duration(i+1) * time.Second)
		require.NoError(t, r.repo.CreateWorkSegmentDoc(context.Background(), nil, repository.WorkSegmentDoc{
			UserID: chatMember.id, SeatID: 3, SessionID: "synthetic-many", SegmentType: repository.WorkState,
			StartedAt: endedAt.Add(-time.Second), EndedAt: endedAt, DurationSec: 1,
		}))
	}
	r.now = start.Add(31 * time.Minute)

	assert.Contains(t, r.mustSay(chatMember, "!break"), "現在1分作業中です")
}

// requireOrderedSegments は、区間が重なりも逆転もせずに並び、長さ（秒）が wantSec と一致することを確認する。
func requireOrderedSegments(t *testing.T, r *chatRoom, wantSec []int) {
	t.Helper()
	segments := readAll[repository.WorkSegmentDoc](r, repository.WorkSegments, "started-at")
	require.Len(t, segments, len(wantSec))
	for i, segment := range segments {
		assert.True(t, segment.EndedAt.After(segment.StartedAt))
		assert.Equal(t, wantSec[i], segment.DurationSec)
		if i > 0 {
			assert.False(t, segment.StartedAt.Before(segments[i-1].EndedAt), "区間が重なっている")
		}
	}
}
