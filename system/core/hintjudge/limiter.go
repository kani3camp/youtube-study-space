package hintjudge

import (
	"sync"
	"time"
)

const (
	// ReplyUserInterval は、同じ人に案内を返す最短の間隔。
	ReplyUserInterval = 10 * time.Minute
	// ReplyGlobalInterval は、誰に対してであっても案内を返す最短の間隔。
	ReplyGlobalInterval = 30 * time.Second
)

// replyLimiter は、案内を返すと仮定したときの頻度制限を数えるためのもの。
// 規則は workspaceapp の missingPrefixHintLimiter と同じだが、状態は別に持つ。
// 利用者 ID はメモリ上だけに持ち、ReplyUserInterval を過ぎたものは次の取得時に消す。
// 全体の最短間隔があるため、保持する利用者は ReplyUserInterval / ReplyGlobalInterval 人を超えない。
type replyLimiter struct {
	mu         sync.Mutex
	lastByUser map[string]time.Time
	lastAny    time.Time
}

// tryAcquire は、userKey に案内を返してよければ記録して true を返す。返さない場合は何も記録しない。
func (l *replyLimiter) tryAcquire(userKey string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !l.lastAny.IsZero() && now.Sub(l.lastAny) < ReplyGlobalInterval {
		return false
	}
	if last, ok := l.lastByUser[userKey]; ok && now.Sub(last) < ReplyUserInterval {
		return false
	}

	if l.lastByUser == nil {
		l.lastByUser = make(map[string]time.Time)
	}
	for key, last := range l.lastByUser {
		if now.Sub(last) >= ReplyUserInterval {
			delete(l.lastByUser, key)
		}
	}
	l.lastByUser[userKey] = now
	l.lastAny = now
	return true
}
