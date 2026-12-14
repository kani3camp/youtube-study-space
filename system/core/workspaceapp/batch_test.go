package workspaceapp

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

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
}

// TestUpdateUserRPBatchReturnsOnlyUnprocessedUserIDs は、UpdateUserRPBatch の戻り値が
// タイムリミットで途中終了した場合も含めて「まだ処理していないユーザーID」だけになることを保証する。
func TestUpdateUserRPBatchReturnsOnlyUnprocessedUserIDs(t *testing.T) {
	start := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	userIDs := []string{"user-1", "user-2", "user-3", "user-4"}

	for _, tc := range []struct {
		name string
		// 開始時刻に続き、各ユーザーの時間チェックで返す開始からの経過時間
		elapsedAtChecks []time.Duration
		wantProcessed   []string
		// wantProcessed のうち UpdateUserRP がエラーになるユーザー
		failingUserIDs []string
		wantRemaining  []string
	}{
		{
			name:            "time limit exceeded midway",
			elapsedAtChecks: []time.Duration{0, 5 * time.Second, 11 * time.Second},
			wantProcessed:   []string{"user-1", "user-2"},
			wantRemaining:   []string{"user-3", "user-4"},
		},
		{
			name:            "failed user is not returned after time limit exceeded",
			elapsedAtChecks: []time.Duration{0, 5 * time.Second, 11 * time.Second},
			wantProcessed:   []string{"user-1", "user-2"},
			failingUserIDs:  []string{"user-2"},
			wantRemaining:   []string{"user-3", "user-4"},
		},
		{
			name:            "all users processed within time limit",
			elapsedAtChecks: []time.Duration{0, 1 * time.Second, 2 * time.Second, 3 * time.Second},
			wantProcessed:   userIDs,
			wantRemaining:   nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockDB := mock_repository.NewMockRepository(ctrl)
			mockClient := mock_repository.NewMockDBClient(ctrl)
			mockDB.EXPECT().FirestoreClient().Return(mockClient).Times(len(tc.wantProcessed))
			mockClient.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
					return f(ctx, &firestore.Transaction{})
				},
			).Times(len(tc.wantProcessed))
			for _, userID := range tc.wantProcessed {
				if slices.Contains(tc.failingUserIDs, userID) {
					mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), userID).
						Return(repository.UserDoc{}, errors.New("read user failed"))
					continue
				}
				// 当日処理済みとして返し、書き込みなしで UpdateUserRP を成功させる。
				mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), userID).
					Return(repository.UserDoc{LastRPProcessed: start}, nil)
			}

			times := []time.Time{start}
			for _, elapsed := range tc.elapsedAtChecks {
				times = append(times, start.Add(elapsed))
			}
			calls := 0
			app := WorkspaceApp{
				Repository:    mockDB,
				alertOwnerBot: moderatorbot.DummyMessageBot{},
				nowFunc: func() time.Time {
					if calls >= len(times) {
						t.Fatalf("currentTime called %d times, want at most %d", calls+1, len(times))
					}
					now := times[calls]
					calls++
					return now
				},
			}

			remaining := app.UpdateUserRPBatch(context.Background(), userIDs, 10)

			assert.Equal(t, tc.wantRemaining, remaining)
		})
	}
}
