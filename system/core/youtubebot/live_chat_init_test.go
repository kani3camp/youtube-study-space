package youtubebot

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
)

// initDBClient は、RunTransaction に渡された ctx を run で使う DBClient。
type initDBClient struct {
	repository.DBClient
	run func(ctx context.Context, f func(context.Context, *firestore.Transaction) error) error
}

func (c initDBClient) RunTransaction(ctx context.Context, f func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
	return c.run(ctx, f)
}

func TestNewYoutubeLiveChatBot_GivesUpOnUnresponsiveFirestore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		controller := mock_repository.NewMockRepository(gomock.NewController(t))
		controller.EXPECT().FirestoreClient().Return(initDBClient{
			run: func(ctx context.Context, _ func(context.Context, *firestore.Transaction) error) error {
				<-ctx.Done()
				return ctx.Err()
			},
		})

		start := time.Now()
		_, err := NewYoutubeLiveChatBot("live-chat-id", controller, t.Context())

		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, initReadTimeout, time.Since(start))
	})
}
