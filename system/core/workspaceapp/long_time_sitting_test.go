package workspaceapp

import (
	"context"
	"testing"
	"testing/synctest"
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

// hangingSeatReads は、座席の読み取りが、接続が戻る recoverAt か ctx の終わりまで応答しない Repository。
type hangingSeatReads struct {
	repository.Repository
	recoverAt time.Time
	reads     int
	completed int
}

func (r *hangingSeatReads) read(ctx context.Context) ([]repository.SeatDoc, error) {
	r.reads++
	if wait := time.Until(r.recoverAt); wait > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err() //nolint:wrapcheck // テスト用の偽物
		case <-time.After(wait):
		}
	}
	r.completed++
	return nil, nil
}

func (r *hangingSeatReads) ReadMemberSeats(ctx context.Context) ([]repository.SeatDoc, error) {
	return r.read(ctx)
}

func (r *hangingSeatReads) ReadGeneralSeats(ctx context.Context) ([]repository.SeatDoc, error) {
	return r.read(ctx)
}

func newHangingSeatReadsApp(outage time.Duration) (*WorkspaceApp, *hangingSeatReads, *spyMessageBot) {
	repo := &hangingSeatReads{recoverAt: time.Now().Add(outage)}
	alerts := &spyMessageBot{}
	return &WorkspaceApp{
		Configs:       &Configs{Constants: repository.ConstantsConfigDoc{MinimumCheckLongTimeSittingIntervalMinutes: 10}},
		Repository:    repo,
		alertOwnerBot: alerts,
	}, repo, alerts
}

// 座席の読み取りが応答しない間も、チェックの間隔ごとに、ルームごとに1回だけ知らせ、応答が戻れば次のチェックから元に戻る。
func TestGoroutineCheckLongTimeSitting_ReportsHangingSeatReadOncePerRoomEachInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		app, repo, alerts := newHangingSeatReadsApp(25 * time.Minute)
		time.AfterFunc(31*time.Minute, cancel)

		app.GoroutineCheckLongTimeSitting(ctx)

		// 0分・10分・20分のチェックは応答がなく、30分のチェックは読み取れる。
		assert.Equal(t, 8, repo.reads)
		assert.Equal(t, 2, repo.completed)
		assert.Len(t, alerts.errors, 6)
		for _, err := range alerts.errors {
			assert.ErrorIs(t, err, context.DeadlineExceeded)
		}
	})
}

// 座席の読み取りが応答しない間に止められたら、読み取りの期限までに戻り、残りのルームのチェックを始めない。
func TestGoroutineCheckLongTimeSitting_StopsWhileSeatReadHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		app, repo, _ := newHangingSeatReadsApp(time.Hour)
		time.AfterFunc(time.Second, cancel)
		start := time.Now()

		app.GoroutineCheckLongTimeSitting(ctx)

		assert.Equal(t, longTimeSittingReadTimeout, time.Since(start))
		assert.Equal(t, 1, repo.reads)
	})
}

// 座席の読み取りの期限は、読み取った後の席の処理には及ばない。
func TestCheckLongTimeSitting_ReadTimeoutDoesNotLimitSeatProcessing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockDB := mock_repository.NewMockRepository(ctrl)
		client := mock_repository.NewMockDBClient(ctrl)
		mockDB.EXPECT().ReadGeneralSeats(gomock.Any()).Return([]repository.SeatDoc{{SeatID: 1}}, nil)
		mockDB.EXPECT().FirestoreClient().Return(client)
		client.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
			func(txCtx context.Context, _ func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
				time.Sleep(2 * longTimeSittingReadTimeout)
				assert.NoError(t, txCtx.Err())
				return nil
			},
		)
		app := &WorkspaceApp{Configs: &Configs{}, Repository: mockDB, alertOwnerBot: moderatorbot.DummyMessageBot{}}

		assert.NoError(t, app.CheckLongTimeSitting(t.Context(), false))
	})
}
