package workspaceapp

import (
	"context"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	"app.modules/core/moderatorbot"
	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

// TestSystem_OrganizeDBResumePreservesV2SeatAppearance は、休憩復帰時の full Set
// （document 全体の更新）で V2 canonical field が保持されることを保証する。
func TestSystem_OrganizeDBResumePreservesV2SeatAppearance(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	v2Seat := repository.SeatDoc{
		SeatID:                  3,
		UserID:                  "user-id",
		UserDisplayName:         "テストユーザー",
		WorkName:                "勉強",
		State:                   repository.BreakState,
		CurrentStateStartedAt:   fixedNow.Add(-30 * time.Minute),
		CurrentStateUntil:       fixedNow.Add(-1 * time.Minute),
		CurrentSegmentStartedAt: fixedNow.Add(-30 * time.Minute),
		Until:                   fixedNow.Add(60 * time.Minute),
		Appearance: repository.SeatAppearance{
			SchemaVersion: 2,
			TopBarColor:   "#ABCDEF",
			Rank:          7,
			RankVisible:   true,
			NumStars:      3,
		},
	}

	mockDB := mock_repository.NewMockRepository(ctrl)
	mockFirestoreClient := mock_repository.NewMockDBClient(ctrl)
	mockFirestoreClient.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).
		DoAndReturn(
			func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
				return f(ctx, &firestore.Transaction{})
			},
		)
	mockDB.EXPECT().FirestoreClient().Return(mockFirestoreClient)
	mockDB.EXPECT().ReadSeatsExpiredBreakUntil(gomock.Any(), fixedNow, false).
		Return([]repository.SeatDoc{v2Seat}, nil)
	mockDB.EXPECT().ReadSeat(gomock.Any(), gomock.Any(), v2Seat.SeatID, false).
		Return(v2Seat, nil)
	mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ *firestore.Transaction, segment repository.WorkSegmentDoc) error {
			assert.Equal(t, repository.BreakState, segment.SegmentType)
			assert.Equal(t, v2Seat.WorkName, segment.WorkName)
			return nil
		})
	mockDB.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), false).
		DoAndReturn(func(_ context.Context, _ *firestore.Transaction, seat repository.SeatDoc, _ bool) error {
			assert.Equal(t, repository.WorkState, seat.State)
			assert.Equal(t, v2Seat.WorkName, seat.WorkName)
			assert.Equal(t, 2, seat.Appearance.SchemaVersion)
			assert.Equal(t, v2Seat.Appearance, seat.Appearance)
			return nil
		})
	mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

	mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).Return(nil)

	app := WorkspaceApp{
		Repository:    mockDB,
		LiveChatBot:   mockLiveChatBot,
		alertOwnerBot: moderatorbot.DummyMessageBot{},
		nowFunc:       func() time.Time { return fixedNow },
	}

	if err := i18n.LoadLocaleFolderFS(); err != nil {
		t.Fatal(err)
	}

	assert.NoError(t, app.OrganizeDBResume(context.Background(), false))
	app.PostOrganizeReplies(context.Background())
}

// 席の処理の途中で時間切れになったら、残りの席を試さずに時間切れを返す。席ごとの失敗は記録しない。
// 時間切れでない失敗は、その席だけを ERROR ログに残して次の席に進む。Discord の応答は待たない。
func TestOrganizeDBStopsAtTimeoutButContinuesAfterSeatFailure(t *testing.T) {
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	seats := []repository.SeatDoc{{SeatID: 1, UserID: "user-1"}, {SeatID: 2, UserID: "user-2"}, {SeatID: 3, UserID: "user-3"}}
	for _, operation := range []struct {
		name  string
		setUp func(repo *mock_repository.MockRepository)
		run   func(app *WorkspaceApp, ctx context.Context) error
	}{
		{"自動退室", func(repo *mock_repository.MockRepository) {
			repo.EXPECT().ReadSeatsExpiredUntil(gomock.Any(), fixedNow, true).Return(seats, nil)
		}, func(app *WorkspaceApp, ctx context.Context) error { return app.OrganizeDBAutoExit(ctx, true) }},
		{"作業再開", func(repo *mock_repository.MockRepository) {
			repo.EXPECT().ReadSeatsExpiredBreakUntil(gomock.Any(), fixedNow, true).Return(seats, nil)
		}, func(app *WorkspaceApp, ctx context.Context) error { return app.OrganizeDBResume(ctx, true) }},
	} {
		for _, tt := range []struct {
			name         string
			timedOut     bool
			wantAttempts int
			wantErrors   int
		}{
			{"時間切れ", true, 1, 0},
			{"席ごとの失敗", false, 3, 3},
		} {
			t.Run(operation.name+"/"+tt.name, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				attempts := 0
				client := mock_repository.NewMockDBClient(ctrl)
				client.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
					func(context.Context, func(context.Context, *firestore.Transaction) error, ...firestore.TransactionOption) error {
						attempts++
						if tt.timedOut {
							cancel()
						}
						return status.Error(codes.DeadlineExceeded, "synthetic timeout")
					}).AnyTimes()
				repo := mock_repository.NewMockRepository(ctrl)
				repo.EXPECT().FirestoreClient().Return(client).AnyTimes()
				operation.setUp(repo)
				alerts := &countingMessageBot{}
				app := &WorkspaceApp{Repository: repo, alertOwnerBot: alerts, nowFunc: func() time.Time { return fixedNow }}
				logs := captureSlog(t)

				err := operation.run(app, ctx)

				if tt.timedOut {
					assert.ErrorIs(t, err, context.Canceled)
				} else {
					assert.NoError(t, err)
				}
				assert.Equal(t, tt.wantAttempts, attempts)
				assert.Zero(t, alerts.count)
				assert.Equal(t, tt.wantErrors, strings.Count(logs.String(), `"level":"ERROR"`))
				assert.Equal(t, tt.wantErrors, strings.Count(logs.String(), `"operation":"`+operation.name+`"`))
				assert.NotContains(t, logs.String(), "user-")
				assert.NotContains(t, logs.String(), "synthetic timeout")
			})
		}
	}
}

type countingMessageBot struct {
	moderatorbot.DummyMessageBot
	count int
}

func (b *countingMessageBot) SendMessageWithError(context.Context, string, error) error {
	b.count++
	return nil
}
