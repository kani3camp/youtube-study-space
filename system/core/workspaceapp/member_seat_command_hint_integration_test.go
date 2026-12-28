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

// 指定した席を断る返信は、指定した席と同じ種類の席に入るコマンドを案内する。
func TestProcessMessageRejectedSeatSuggestsSameRoomCommand(t *testing.T) {
	const (
		occupied = "さん、その番号の席は今は使えません。他の空いている席を選ぶか、「%s」で席を指定せずに入室してください🪑"
		limited  = "さん、その番号の席は長時間入室制限のためしばらく使えません。他の空いている席を選ぶか、「%s」で席を指定せずに入室してください⏳"
		joinOnly = "さん、メンバー限定席に座るには、メンバー登録が必要です🍀"
	)
	for _, tc := range []struct {
		name          string
		user          chatUser
		message, want string
		suggested     string // 案内するコマンド。空なら、そのコマンドの案内はない
		wantMember    bool   // 案内に従って入る席がメンバー限定席か
		isLimited     bool   // 席が空いていて、長時間入室の制限で断られる
	}{
		{name: "メンバー席・使用中", user: chatMember, message: "/3", want: occupied, suggested: "/in", wantMember: true},
		{name: "メンバー席・存在しない番号", user: chatMember, message: "/99", want: occupied, suggested: "/in", wantMember: true},
		{name: "メンバー席・長時間の制限", user: chatMember, message: "/3", want: limited, suggested: "/in", wantMember: true, isLimited: true},
		{name: "メンバーの一般席・使用中", user: chatMember, message: "!3", want: occupied, suggested: "!in"},
		{name: "メンバーの一般席・長時間の制限", user: chatMember, message: "!3", want: limited, suggested: "!in", isLimited: true},
		{name: "一般席・使用中", user: chatViewer, message: "!3", want: occupied, suggested: "!in"},
		{name: "一般席・長時間の制限", user: chatViewer, message: "!3", want: limited, suggested: "!in", isLimited: true},
		{name: "メンバーでない人のメンバー席・使用中", user: chatViewer, message: "/3", want: joinOnly},
		{name: "メンバーでない人のメンバー席・長時間の制限", user: chatViewer, message: "/3", want: joinOnly, isLimited: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newChatRoom(t)
			ctx := context.Background()
			isMemberSeat := strings.HasPrefix(tc.message, "/")
			if tc.isLimited {
				require.NoError(t, r.repo.CreateSeatLimitInBLACKList(ctx, 3, tc.user.id, r.now, r.now.Add(time.Hour), isMemberSeat))
			} else {
				other := chatUser{id: "UCsyntheticChatOther00001", name: "先に座った人", member: true}
				r.mustSay(other, tc.message[:1]+"3")
			}

			reply := r.mustSay(tc.user, tc.message)

			assert.Equal(t, "@"+tc.user.name+" "+strings.ReplaceAll(tc.want, "%s", tc.suggested), reply)
			assert.Empty(t, r.seatOf(tc.user))
			if tc.suggested == "" {
				return
			}
			r.mustSay(tc.user, tc.suggested)
			_, err := r.repo.ReadSeatWithUserID(ctx, nil, tc.user.id, tc.wantMember)
			assert.NoError(t, err, "案内に従うと、指定した席と同じ種類の席に入る")
		})
	}
}

// 座っている人が席を移れなかったときの返信は、そのとおりに打つと席が変わるコマンドを案内する。
func TestProcessMessageRejectedSeatMoveSuggestsCommandThatMoves(t *testing.T) {
	const (
		occupied = "さん、その番号の席は今は使えません。他の空いている席の番号を選ぶか、「%s」で空いている席に移ってください🪑"
		limited  = "さん、その番号の席は長時間入室制限のためしばらく使えません。他の空いている席の番号を選ぶか、「%s」で空いている席に移ってください⏳"
	)
	for _, tc := range []struct {
		name          string
		user          chatUser
		enter         string // 先に座る席
		message, want string
		suggested     string // 案内するコマンド
		fromMember    bool   // 先に座る席がメンバー限定席か
		isLimited     bool   // 席が空いていて、長時間入室の制限で断られる
	}{
		{name: "一般席から使用中の一般席", user: chatViewer, enter: "!2", message: "!3", want: occupied, suggested: "!0"},
		{name: "一般席から存在しない番号", user: chatViewer, enter: "!2", message: "!99", want: occupied, suggested: "!0"},
		{name: "一般席から長時間の制限の一般席", user: chatViewer, enter: "!2", message: "!3", want: limited, suggested: "!0", isLimited: true},
		{name: "メンバー席から使用中のメンバー席", user: chatMember, enter: "/2", message: "/3", want: occupied, suggested: "/0", fromMember: true},
		{name: "メンバー席から長時間の制限のメンバー席", user: chatMember, enter: "/2", message: "/3", want: limited, suggested: "/0", fromMember: true, isLimited: true},
		{name: "一般席から使用中のメンバー席", user: chatMember, enter: "!2", message: "/3", want: occupied, suggested: "/0"},
		{name: "メンバー席から使用中の一般席", user: chatMember, enter: "/2", message: "!3", want: occupied, suggested: "!0", fromMember: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newChatRoom(t)
			ctx := context.Background()
			targetMember := strings.HasPrefix(tc.message, "/")
			r.mustSay(tc.user, tc.enter)
			if tc.isLimited {
				require.NoError(t, r.repo.CreateSeatLimitInBLACKList(ctx, 3, tc.user.id, r.now, r.now.Add(time.Hour), targetMember))
			} else {
				other := chatUser{id: "UCsyntheticChatOther00001", name: "先に座った人", member: true}
				r.mustSay(other, tc.message[:1]+"3")
			}

			reply := r.mustSay(tc.user, tc.message)

			assert.Equal(t, "@"+tc.user.name+" "+strings.ReplaceAll(tc.want, "%s", tc.suggested), reply)
			kept, err := r.repo.ReadSeatWithUserID(ctx, nil, tc.user.id, tc.fromMember)
			require.NoError(t, err)
			assert.Equal(t, 2, kept.SeatID, "断られた人は、元の席に座ったまま")

			r.mustSay(tc.user, tc.suggested)
			moved, err := r.repo.ReadSeatWithUserID(ctx, nil, tc.user.id, targetMember)
			require.NoError(t, err, "案内に従うと、指定した席と同じ種類の席に移る")
			assert.Equal(t, 1, moved.SeatID, "空いている一番小さい番号の席に移る")
		})
	}
}

// 退室の時刻を過ぎた !resume への返信は、座っていた席と同じ種類の席に入り直すコマンドを案内する。
// 着席した後にメンバーの資格を失った人には、メンバー限定席に入れないため、一般席に入るコマンドを案内する。
func TestProcessMessageResumeAfterExitTimeSuggestsUsableCommand(t *testing.T) {
	for _, tc := range []struct {
		name, enter, suggested string
		isMemberSeat           bool // 座っていた席
		lostMembership         bool // 着席した後に、メンバーの資格を失う
		wantMemberSeat         bool // 案内に従って入る席
	}{
		{"メンバー席", "/3 数学 min 60", "/in", true, false, true},
		{"メンバーの一般席", "!3 数学 min 60", "!in", false, false, false},
		{"資格を失った人のメンバー席", "/3 数学 min 60", "!in", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newChatRoom(t)
			start := r.now
			r.mustSay(chatMember, tc.enter)
			r.now = start.Add(55 * time.Minute)
			r.mustSay(chatMember, "!break 10")
			r.now = start.Add(65*time.Minute + 20*time.Second)

			returning := chatMember
			returning.member = !tc.lostMembership
			reply := r.mustSay(returning, "!resume")

			assert.Equal(t, "@"+chatMember.name+" さん、自動退室の時刻を過ぎたため再開できません🙏 続ける場合は、自動退室のあとに「"+tc.suggested+"」で入り直してください", reply)
			r.now = start.Add(65*time.Minute + 40*time.Second)
			require.NoError(t, r.app.OrganizeDB(context.Background(), tc.isMemberSeat))
			require.Empty(t, r.seatOf(chatMember))
			r.mustSay(returning, tc.suggested)
			seat, err := r.repo.ReadSeatWithUserID(context.Background(), nil, chatMember.id, tc.wantMemberSeat)
			require.NoError(t, err, "案内に従うと、席に入れる")
			assert.Equal(t, repository.WorkState, seat.State)
		})
	}
}
