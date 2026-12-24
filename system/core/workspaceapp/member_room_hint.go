package workspaceapp

import (
	"context"
	"log/slog"
	"sync"
	"time"
	"unicode/utf8"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/usecase"
	"app.modules/core/youtubebot"
)

const (
	// memberRoomHintInterval は、同じ人にメンバー限定ルームの案内を出す最短の間隔。
	memberRoomHintInterval = 30 * 24 * time.Hour
	// maxMemberRoomHintUsers は、案内を出した人を覚える人数の上限。
	maxMemberRoomHintUsers = 1000
)

// memberRoomHints は、メンバー限定ルームの案内を出した人と回数を覚える。ゼロ値で使え、複数の goroutine から呼んでよい。
// 状態はメモリだけに持ち、再起動で消える。間隔を過ぎた利用者の識別子は、次に案内を出すかを判定するときに消す。
type memberRoomHints struct {
	mu         sync.Mutex
	lastByUser map[string]time.Time
	posted     int
}

// tryAcquire は、userID に案内を出してよければ記録して true を返す。
// 覚える人数が上限に達している間は、間隔を守れなくなるため、新しい人には出さない。
func (h *memberRoomHints) tryAcquire(userID string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	for id, last := range h.lastByUser {
		if now.Sub(last) >= memberRoomHintInterval {
			delete(h.lastByUser, id)
		}
	}
	if _, ok := h.lastByUser[userID]; ok || len(h.lastByUser) >= maxMemberRoomHintUsers {
		return false
	}
	if h.lastByUser == nil {
		h.lastByUser = make(map[string]time.Time)
	}
	h.lastByUser[userID] = now
	return true
}

// recordPosted は、案内を投稿できた回数を数え、起動してからの累計だけをログに出す。誰に出したかは渡さない。
func (h *memberRoomHints) recordPosted(ctx context.Context) {
	h.mu.Lock()
	h.posted++
	posted := h.posted
	h.mu.Unlock()
	slog.InfoContext(ctx, "member room hint posted", "posted_since_start", posted)
}

// takeMemberRoomHint は、メンバーが一般席へ新しく入室したときに、入室の返信 reply の末尾へ足す案内を返す。
// 出さないときは空文字を返し、同じ人への間隔も消費しない。reply と合わせて1投稿に収まらないときも出さない。
func (app *WorkspaceApp) takeMemberRoomHint(result usecase.Result, reply string) string {
	if !app.Configs.Constants.YoutubeMembershipEnabled || !app.ProcessedUserIsMember || app.ProcessedUserIsModeratorOrOwner {
		return ""
	}
	if !enteredGeneralSeatWithoutOtherHint(result) {
		return ""
	}
	hint := i18nmsg.CommandInMemberRoomHint(utils.MemberInCommand)
	if utf8.RuneCountInString(reply+hint) > youtubebot.MaxLiveChatMessageLength {
		return ""
	}
	if !app.memberRoomHints.tryAcquire(app.ProcessedUserID, app.currentTime()) {
		return ""
	}
	return hint
}

// enteredGeneralSeatWithoutOtherHint は、一般席への新しい入室で、席番号の案内（replySeatNumberHint）が続かないかを返す。
// `!in 117` には席の選び方の案内が別に出るため、そちらを優先する。
func enteredGeneralSeatWithoutOtherHint(result usecase.Result) bool {
	for _, event := range result.Events {
		if entered, ok := event.(usecase.SeatEntered); ok && !entered.IsMemberSeat {
			_, looksLikeSeatNumber := utils.DetectSeatNumberHint(utils.InCommand + utils.HalfWidthSpace + entered.WorkName)
			return !looksLikeSeatNumber
		}
	}
	return false
}
