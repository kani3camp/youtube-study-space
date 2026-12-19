//go:build integration

package repository_test

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
	"app.modules/internal/integrationtest"
)

func TestMemberWelcomeClaimSurvivesRestartAndAllowsOnlyOneConcurrentPost(t *testing.T) {
	integrationtest.ResetFirestore(t)
	ctx := t.Context()
	firstBot := newTestRepository(t)
	secondBot := newTestRepository(t)
	expireAt := time.Now().Add(24 * time.Hour)

	var attempts sync.WaitGroup
	claimed := make(chan bool, 2)
	for _, bot := range []*repository.FirestoreControllerImplements{firstBot, secondBot} {
		attempts.Go(func() {
			ok, err := bot.ClaimMemberWelcome(ctx, "same-event", expireAt)
			assert.NoError(t, err)
			claimed <- ok
		})
	}
	attempts.Wait()
	close(claimed)
	var successes int
	for ok := range claimed {
		if ok {
			successes++
		}
	}
	require.Equal(t, 1, successes)

	restartedBot := newTestRepository(t)
	ok, err := restartedBot.ClaimMemberWelcome(ctx, "same-event", expireAt)
	require.NoError(t, err)
	assert.False(t, ok)
	ok, err = restartedBot.ClaimMemberWelcome(ctx, "another-event", expireAt)
	require.NoError(t, err)
	assert.True(t, ok)
}
