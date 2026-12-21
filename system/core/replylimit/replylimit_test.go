package replylimit

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLimiter_KeepsBoundedState(t *testing.T) {
	var limiter Limiter
	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)

	// 全体の最短間隔ちょうどで、毎回別の人が対象になり続ける。
	maxEntries := int(UserInterval/GlobalInterval) + 1
	for i := range 1000 {
		now = now.Add(GlobalInterval)
		require.True(t, limiter.TryAcquire(fmt.Sprintf("user_%d", i), now))
		require.LessOrEqual(t, len(limiter.lastByUser), maxEntries)
	}
}

func TestLimiter_RejectedAttemptDoesNotRecord(t *testing.T) {
	var limiter Limiter
	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)

	require.True(t, limiter.TryAcquire("user_a", now))
	require.False(t, limiter.TryAcquire("user_b", now.Add(time.Second)))

	assert.NotContains(t, limiter.lastByUser, "user_b")
	assert.Equal(t, now, limiter.lastAny)
}

func TestLimiter_Intervals(t *testing.T) {
	var limiter Limiter
	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)

	require.True(t, limiter.TryAcquire("user_a", now))
	assert.False(t, limiter.TryAcquire("user_b", now.Add(GlobalInterval-time.Second)), "全体の間隔内")
	assert.True(t, limiter.TryAcquire("user_b", now.Add(GlobalInterval)), "全体の間隔を過ぎれば別の人に返す")
	assert.False(t, limiter.TryAcquire("user_a", now.Add(UserInterval-time.Second)), "同じ人は10分未満なら返さない")
	assert.True(t, limiter.TryAcquire("user_a", now.Add(UserInterval)), "10分たてば返す")
}

func TestLimiter_ConcurrentUseIsRaceFree(t *testing.T) {
	var limiter Limiter
	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 100 {
				limiter.TryAcquire(fmt.Sprintf("user_%d_%d", g, i), now.Add(time.Duration(i)*time.Minute))
			}
		}()
	}
	wg.Wait()
}

func TestLimiter_WouldAllowMatchesTryAcquireWithoutRecording(t *testing.T) {
	var limiter Limiter
	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)

	require.True(t, limiter.WouldAllow("user_a", now))
	require.True(t, limiter.WouldAllow("user_a", now), "確認だけでは枠を使わない")
	require.True(t, limiter.TryAcquire("user_a", now))

	assert.False(t, limiter.WouldAllow("user_b", now.Add(GlobalInterval-time.Second)), "全体の間隔内")
	assert.True(t, limiter.WouldAllow("user_b", now.Add(GlobalInterval)))
	assert.False(t, limiter.WouldAllow("user_a", now.Add(UserInterval-time.Second)), "同じ人は10分未満なら返さない")
	assert.True(t, limiter.WouldAllow("user_a", now.Add(UserInterval)))
	assert.NotContains(t, limiter.lastByUser, "user_b")
}
