// Package replylimit は、Bot が案内を返す頻度の制限を数える。
//
// 同じ人には UserInterval、誰に対してであっても GlobalInterval 以内には返さない。
// `!` の付け忘れへの案内（workspaceapp）と、返信せずに件数だけを数える判定（hintjudge）が、
// 同じ規則を、それぞれ別の Limiter の状態で使う。
package replylimit

import (
	"sync"
	"time"
)

const (
	// UserInterval は、同じ人に案内を返す最短の間隔。
	UserInterval = 10 * time.Minute
	// GlobalInterval は、誰に対してであっても案内を返す最短の間隔。
	// 複数人が続けて対象になっても、チャットが案内で埋まらないようにする。
	GlobalInterval = 30 * time.Second
)

// Limiter は案内の返信頻度を制限する。ゼロ値で使える。
// 状態はメモリ上だけに持ち、再起動で消える。利用者の識別子は UserInterval を過ぎたものを、次に TryAcquire が true を返すときに消す。
// 全体の最短間隔があるため、保持する利用者は直近 UserInterval の間に高々 UserInterval / GlobalInterval 人で、
// 件数は増え続けない。複数の goroutine から呼んでよい。
type Limiter struct {
	mu         sync.Mutex
	lastByUser map[string]time.Time
	lastAny    time.Time
}

// WouldAllow は、いま TryAcquire を呼べば true になるかを、何も記録せずに返す。
// 案内の要否を調べるための読み取りを、返せない発言では省くために使う。
// 確認から TryAcquire までに別の goroutine が枠を使うことがあるため、返すかどうかの最終判断は TryAcquire で行う。
func (l *Limiter) WouldAllow(userKey string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.allowedLocked(userKey, now)
}

// TryAcquire は、userKey に案内を返してよければ記録して true を返す。返さない場合は何も記録しない。
func (l *Limiter) TryAcquire(userKey string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !l.allowedLocked(userKey, now) {
		return false
	}

	if l.lastByUser == nil {
		l.lastByUser = make(map[string]time.Time)
	}
	for key, last := range l.lastByUser {
		if now.Sub(last) >= UserInterval {
			delete(l.lastByUser, key)
		}
	}
	l.lastByUser[userKey] = now
	l.lastAny = now
	return true
}

func (l *Limiter) allowedLocked(userKey string, now time.Time) bool {
	if !l.lastAny.IsZero() && now.Sub(l.lastAny) < GlobalInterval {
		return false
	}
	if last, ok := l.lastByUser[userKey]; ok && now.Sub(last) < UserInterval {
		return false
	}
	return true
}
