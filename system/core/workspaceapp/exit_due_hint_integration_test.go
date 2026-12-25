//go:build integration

package workspaceapp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
)

const exitDueHintJA = "まもなく自動で退室します。続けるなら !more"

// 退室の時刻を過ぎた作業中の席への !in と !change には、続ける方法を足す。案内どおり !more を送ると、自動退室の対象から外れる。
func TestProcessMessageExitDueHintLeadsToWorkingMore(t *testing.T) {
	for _, tc := range []struct {
		name           string
		user           chatUser
		enter, message string
		sec            int // message を送る時刻（入室からの秒）。退室の時刻は 3600
		more           string
	}{
		{"作業名の更新", chatViewer, "!3 数学 min 60", "!in 英語", 3620, "!more"},
		{"オプションのない!in", chatViewer, "!3 数学 min 60", "!in", 3620, "!more"},
		{"同じ席番号", chatViewer, "!3 数学 min 60", "!3 英語", 3620, "!more 30"},
		{"注文", chatViewer, "!3 数学 min 60", "!in order 1", 3620, "!more"},
		{"変更できない時間の指定", chatViewer, "!3 数学 min 60", "!in 英語 min 60", 3620, "!more"},
		{"別の席へ移動", chatViewer, "!3 数学 min 60", "!2 英語", 3620, "!more"},
		{"メンバー席へ移動", chatMember, "!3 数学 min 60", "/2 英語", 3620, "!more"},
		{"残り1分未満の移動で残り0分になる", chatViewer, "!3 数学 min 60", "!2", 3590, "!more"},
		{"メンバー席", chatMember, "/3 数学 min 60", "/in 英語", 3620, "!more"},
		{"change", chatViewer, "!3 数学 min 60", "!change 英語", 3620, "!more"},
		{"changeで変更できない時間の指定", chatViewer, "!3 数学 min 60", "!change min 60", 3620, "!more"},
		{"メンバー席のchange", chatMember, "/3 数学 min 60", "!change 英語", 3620, "!more"},
		{"退室の時刻ちょうど", chatViewer, "!3 数学 min 60", "!change 英語", 3600, "!more"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newChatRoom(t)
			start := r.now
			at := func(sec int) { r.now = start.Add(time.Duration(sec) * time.Second) }
			r.mustSay(tc.user, tc.enter)

			at(tc.sec)
			reply := r.mustSay(tc.user, tc.message)
			assert.True(t, strings.HasSuffix(reply, exitDueHintJA), "返信: %s", reply)

			at(tc.sec + 10)
			assert.NotContains(t, r.mustSay(tc.user, tc.more), exitDueHintJA)
			at(tc.sec + 60)
			for _, isMemberRoom := range []bool{false, true} {
				require.NoError(t, r.app.OrganizeDB(context.Background(), isMemberRoom))
			}
			seats := seatsOfUser(t, r.repo.FirestoreControllerImplements, tc.user.id)
			require.Len(t, seats, 1, "案内どおり続けたのに退室になった")
			assert.GreaterOrEqual(t, seats[0].RemainingWorkMin(r.now), 25)
		})
	}
}

// 退室の時刻の前、退室の時刻が先へ延びたとき、休憩中の席では、続ける方法を足さない。
func TestProcessMessageNoExitDueHint(t *testing.T) {
	for _, tc := range []struct {
		name, breakCommand, message string
		sec                         int
		wantState                   repository.SeatState
	}{
		{"時刻の前のin", "", "!in 英語", 3599, repository.WorkState},
		{"時刻の前のchange", "", "!change 英語", 3599, repository.WorkState},
		{"時刻の前の移動", "", "!2", 3000, repository.WorkState},
		{"inで延びた", "", "!in 英語 min 120", 3620, repository.WorkState},
		{"changeで延びた", "", "!change min 120", 3620, repository.WorkState},
		{"移動と同時に延びた", "", "!2 min 60", 3620, repository.WorkState},
		{"休憩中のin", "!break 10", "!in 英語", 3920, repository.BreakState},
		{"休憩中のchange", "!break 10", "!change 英語", 3920, repository.BreakState},
		{"休憩中の移動", "!break 10", "!2", 3920, repository.BreakState},
		{"休憩が上限のin", "!break 60", "!in 英語", 6920, repository.BreakState},
		{"休憩が上限のchange", "!break 60", "!change 英語", 6920, repository.BreakState},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newChatRoom(t)
			start := r.now
			r.mustSay(chatViewer, "!3 数学 min 60")
			if tc.breakCommand != "" {
				r.now = start.Add(55 * time.Minute)
				r.mustSay(chatViewer, tc.breakCommand)
			}

			r.now = start.Add(time.Duration(tc.sec) * time.Second)
			reply := r.mustSay(chatViewer, tc.message)

			assert.NotContains(t, reply, "まもなく")
			assert.NotContains(t, reply, "!more")
			seats := seatsOfUser(t, r.repo.FirestoreControllerImplements, chatViewer.id)
			require.Len(t, seats, 1)
			assert.Equal(t, tc.wantState, seats[0].State)
		})
	}
}

// 1投稿に収まらないときは、案内を宛名付きの次の投稿に回し、コマンドが途中で切れないようにする。
func TestProcessMessageExitDueHintGoesToNextPostWhenReplyIsLong(t *testing.T) {
	for _, command := range []string{"!in ", "!change "} {
		t.Run(command, func(t *testing.T) {
			r := newChatRoom(t)
			r.mustSay(chatViewer, "!3 数学 min 60")
			r.now = r.now.Add(3620 * time.Second)

			replies, err := r.say(chatViewer, command+strings.Repeat("あ", 180))

			require.NoError(t, err)
			require.Len(t, replies, 2)
			assert.NotContains(t, replies[0], exitDueHintJA)
			assert.Equal(t, "@花 さん、"+exitDueHintJA, replies[1])
		})
	}
}
