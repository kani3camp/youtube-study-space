package workspaceapp

import (
	"context"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"app.modules/core/moderatorbot"
	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
)

// 居座りチェックのループは、待機中に ctx がキャンセルされると最小間隔を待たずに戻る。
func TestGoroutineCheckLongTimeSitting_StopsWhenContextIsCanceled(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDB := mock_repository.NewMockRepository(ctrl)
	checked := make(chan struct{}, 2)
	mockDB.EXPECT().ReadMemberSeats(gomock.Any()).Return(nil, nil).AnyTimes()
	mockDB.EXPECT().ReadGeneralSeats(gomock.Any()).DoAndReturn(func(context.Context) ([]repository.SeatDoc, error) {
		checked <- struct{}{}
		return nil, nil
	}).AnyTimes()
	app := &WorkspaceApp{
		Configs:       &Configs{Constants: repository.ConstantsConfigDoc{MinimumCheckLongTimeSittingIntervalMinutes: 60}},
		Repository:    mockDB,
		alertOwnerBot: moderatorbot.DummyMessageBot{},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.GoroutineCheckLongTimeSitting(ctx)
	}()

	select {
	case <-checked:
	case <-time.After(5 * time.Second):
		t.Fatal("居座りチェックが実行されない")
	}
	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ctx をキャンセルしても居座りチェックのループが止まらない")
	}
}

// キャンセル済みの ctx では、待機時間が0でも次の居座りチェックを始めない。
func TestGoroutineCheckLongTimeSitting_DoesNotStartCheckAfterCancel(t *testing.T) {
	t.Run("ループ開始前にキャンセル済み", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		// 座席の読み取りが1回でも起きれば gomock が想定外の呼び出しとして失敗させる。
		mockDB := mock_repository.NewMockRepository(ctrl)
		app := &WorkspaceApp{
			Configs:       &Configs{Constants: repository.ConstantsConfigDoc{MinimumCheckLongTimeSittingIntervalMinutes: 0}},
			Repository:    mockDB,
			alertOwnerBot: moderatorbot.DummyMessageBot{},
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		app.GoroutineCheckLongTimeSitting(ctx)
	})

	t.Run("メンバー席のチェック中にキャンセル", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockDB := mock_repository.NewMockRepository(ctrl)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		mockDB.EXPECT().ReadMemberSeats(gomock.Any()).DoAndReturn(func(context.Context) ([]repository.SeatDoc, error) {
			cancel()
			return nil, nil
		}).Times(1)
		app := &WorkspaceApp{
			Configs:       &Configs{Constants: repository.ConstantsConfigDoc{MinimumCheckLongTimeSittingIntervalMinutes: 0}},
			Repository:    mockDB,
			alertOwnerBot: moderatorbot.DummyMessageBot{},
		}

		app.GoroutineCheckLongTimeSitting(ctx)
	})
}

// 席の処理中にキャンセルされたら、その席の処理はキャンセルされない ctx で終え、次の席へは進まない。
func TestCheckLongTimeSitting_FinishesCurrentSeatAfterCancel(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDB := mock_repository.NewMockRepository(ctrl)
	client := mock_repository.NewMockDBClient(ctrl)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	mockDB.EXPECT().ReadGeneralSeats(gomock.Any()).Return([]repository.SeatDoc{{SeatID: 1}, {SeatID: 2}}, nil)
	mockDB.EXPECT().FirestoreClient().Return(client)
	// 2席目へ進むと、トランザクションの2回目の呼び出しとして gomock が失敗させる。
	client.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
		func(txCtx context.Context, _ func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
			cancel()
			assert.NoError(t, txCtx.Err())
			return nil
		},
	)
	app := &WorkspaceApp{Configs: &Configs{}, Repository: mockDB, alertOwnerBot: moderatorbot.DummyMessageBot{}}

	assert.NoError(t, app.CheckLongTimeSitting(ctx, false))
}
