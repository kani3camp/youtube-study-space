package workspaceapp

import "time"

const (
	// recentBlockDuration は、ブロックの対象にした人の発言を処理しない長さ。ブロックより前に送られ、取得済みのページに残っている発言を処理し終える長さにする。
	// モデレーターがブロックを解除しても、この間は処理しない。長く締め出さないよう、これより延ばさない。
	recentBlockDuration = 5 * time.Minute
	// maxRecentBlocks は、覚えておく人数の上限。いっぱいのときは、いちばん古い人を忘れる。
	maxRecentBlocks = 1000
)

// recentBlocks は、少し前にブロックの対象にした人を覚える。ゼロ値で使える。
// 状態はメモリ上だけに持ち、再起動で消える。発言を1件ずつ処理する ProcessMessage だけが呼ぶため、排他はしない。
type recentBlocks struct {
	until map[string]time.Time
}

func (b *recentBlocks) add(userID string, now time.Time) {
	if b.until == nil {
		b.until = make(map[string]time.Time)
	}
	if _, known := b.until[userID]; !known && len(b.until) >= maxRecentBlocks {
		var oldest string
		for id, until := range b.until {
			if oldest == "" || until.Before(b.until[oldest]) {
				oldest = id
			}
		}
		delete(b.until, oldest)
	}
	b.until[userID] = now.Add(recentBlockDuration)
}

func (b *recentBlocks) contains(userID string, now time.Time) bool {
	until, known := b.until[userID]
	if known && !until.After(now) {
		delete(b.until, userID)
		return false
	}
	return known
}
