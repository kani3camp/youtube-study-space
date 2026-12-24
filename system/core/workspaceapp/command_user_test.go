package workspaceapp

import (
	"context"
	"fmt"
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
	mock_myfirestore "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

// TODO: 各ケースでちゃんとエラーがハンドリングされること（返されること、ハンドリングされること）

func TestSystem_ShowUserInfo(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	jst := timeutil.JapanLocation()

	// 連続日数は !info でいつも出し、日本時間の日付の差で数える。ランクポイントとランク表示は出さない。
	showUserInfoTestCases := []struct {
		name                 string
		now                  time.Time
		infoOption           utils.InfoOption
		userDoc              repository.UserDoc
		currentSeatDoc       *repository.SeatDoc
		expectedReplyMessage string
	}{
		{
			name:                 "連続していない利用者（退室時）",
			infoOption:           utils.InfoOption{},
			expectedReplyMessage: "@テストユーザー さん ［⏱️本日の作業時間：0分］ ［📊累計作業時間：0分］［🏃連続日数：なし］",
		},
		{
			name:       "連続していない利用者（入室時）",
			infoOption: utils.InfoOption{},
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  1,
				UserID:                  "test_user_id",
				State:                   repository.WorkState,
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
			},
			expectedReplyMessage: "@テストユーザー さん ［⏱️本日の作業時間：10分］ ［📊累計作業時間：10分］［🏃連続日数：なし］",
		},
		{
			name:       "詳細（d）なしでも連続日数を出す",
			infoOption: utils.InfoOption{},
			userDoc: repository.UserDoc{
				IsContinuousActive:          true,
				CurrentActivityStateStarted: time.Date(2025, time.December, 30, 9, 0, 0, 0, jst),
				LastEntered:                 time.Date(2026, time.January, 1, 8, 0, 0, 0, jst),
				LastExited:                  time.Date(2026, time.January, 1, 9, 0, 0, 0, jst),
			},
			expectedReplyMessage: "@テストユーザー さん ［⏱️本日の作業時間：0分］ ［📊累計作業時間：0分］［🏃連続3日目］",
		},
		{
			name:       "ランクポイントとランク表示は、オンの人にも出さない",
			infoOption: utils.InfoOption{},
			userDoc: repository.UserDoc{
				RankVisible:                 true,
				RankPoint:                   12345,
				IsContinuousActive:          true,
				CurrentActivityStateStarted: fixedNow,
				LastEntered:                 fixedNow.Add(-2 * time.Hour),
				LastExited:                  fixedNow.Add(-1 * time.Hour),
			},
			expectedReplyMessage: "@テストユーザー さん ［⏱️本日の作業時間：0分］ ［📊累計作業時間：0分］［🏃連続1日目］",
		},
		{
			name:       "23時に始まった連続は、24時間経つ前の翌日1時に2日目になる",
			now:        time.Date(2026, time.January, 1, 1, 0, 0, 0, jst),
			infoOption: utils.InfoOption{},
			userDoc: repository.UserDoc{
				IsContinuousActive:          true,
				CurrentActivityStateStarted: time.Date(2025, time.December, 31, 23, 0, 0, 0, jst),
				LastEntered:                 time.Date(2025, time.December, 31, 23, 0, 0, 0, jst),
				LastExited:                  time.Date(2026, time.January, 1, 0, 30, 0, 0, jst),
			},
			expectedReplyMessage: "@テストユーザー さん ［⏱️本日の作業時間：0分］ ［📊累計作業時間：0分］［🏃連続2日目］",
		},
		{
			name:       "23時50分に席を移動して0時をまたいで座っている人は、今日まで数える",
			now:        time.Date(2026, time.January, 1, 0, 30, 0, 0, jst),
			infoOption: utils.InfoOption{},
			userDoc: repository.UserDoc{
				IsContinuousActive:          true,
				CurrentActivityStateStarted: time.Date(2025, time.December, 31, 22, 0, 0, 0, jst),
				LastEntered:                 time.Date(2025, time.December, 31, 23, 50, 0, 0, jst),
				LastExited:                  time.Date(2025, time.December, 31, 23, 50, 0, 0, jst),
			},
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  2,
				UserID:                  "test_user_id",
				State:                   repository.WorkState,
				EnteredAt:               time.Date(2025, time.December, 31, 23, 50, 0, 0, jst),
				CurrentStateStartedAt:   time.Date(2025, time.December, 31, 23, 50, 0, 0, jst),
				CurrentSegmentStartedAt: time.Date(2025, time.December, 31, 23, 50, 0, 0, jst),
			},
			expectedReplyMessage: "@テストユーザー さん ［⏱️本日の作業時間：30分］ ［📊累計作業時間：40分］［🏃連続2日目］",
		},
		{
			name:       "23時50分に入室と同時に退室した人は、昨日まで数える",
			now:        time.Date(2026, time.January, 1, 0, 30, 0, 0, jst),
			infoOption: utils.InfoOption{},
			userDoc: repository.UserDoc{
				IsContinuousActive:          true,
				CurrentActivityStateStarted: time.Date(2025, time.December, 31, 22, 0, 0, 0, jst),
				LastEntered:                 time.Date(2025, time.December, 31, 23, 50, 0, 0, jst),
				LastExited:                  time.Date(2025, time.December, 31, 23, 50, 0, 0, jst),
			},
			expectedReplyMessage: "@テストユーザー さん ［⏱️本日の作業時間：0分］ ［📊累計作業時間：0分］［🏃連続1日目］",
		},
		{
			name:       "昨日まで来ていて今日はまだの人は、昨日までの日数を出す",
			infoOption: utils.InfoOption{},
			userDoc: repository.UserDoc{
				IsContinuousActive:          true,
				CurrentActivityStateStarted: time.Date(2025, time.December, 30, 9, 0, 0, 0, jst),
				LastEntered:                 time.Date(2025, time.December, 31, 20, 0, 0, 0, jst),
				LastExited:                  time.Date(2025, time.December, 31, 22, 0, 0, 0, jst),
			},
			expectedReplyMessage: "@テストユーザー さん ［⏱️本日の作業時間：0分］ ［📊累計作業時間：0分］［🏃連続2日目］",
		},
		{
			name:       "一昨日以前が最後なら、連続の状態が残っていても「なし」と出す",
			infoOption: utils.InfoOption{},
			userDoc: repository.UserDoc{
				IsContinuousActive:          true,
				CurrentActivityStateStarted: time.Date(2025, time.December, 20, 9, 0, 0, 0, jst),
				LastEntered:                 time.Date(2025, time.December, 29, 20, 0, 0, 0, jst),
				LastExited:                  time.Date(2025, time.December, 29, 22, 0, 0, 0, jst),
			},
			expectedReplyMessage: "@テストユーザー さん ［⏱️本日の作業時間：0分］ ［📊累計作業時間：0分］［🏃連続日数：なし］",
		},
		{
			name:       "詳細（d）には、連続日数のほかにランク表示の行を出さない",
			infoOption: utils.InfoOption{ShowDetails: true},
			userDoc: repository.UserDoc{
				RankVisible:                 true,
				RankPoint:                   12345,
				IsContinuousActive:          true,
				CurrentActivityStateStarted: time.Date(2025, time.December, 31, 12, 0, 0, 0, jst),
				LastEntered:                 time.Date(2026, time.January, 1, 8, 0, 0, 0, jst),
				LastExited:                  time.Date(2026, time.January, 1, 9, 0, 0, 0, jst),
				DefaultStudyMin:             60,
				FavoriteColor:               utils.ColorHoursFrom1000,
				RegistrationDate:            time.Date(2025, time.December, 1, 12, 0, 0, 0, jst),
			},
			expectedReplyMessage: "@テストユーザー さん ［⏱️本日の作業時間：0分］ ［📊累計作業時間：0分］［🏃連続2日目］" +
				"［⏱️デフォルト作業時間：60分］［🎨お気に入りカラー：ピンク］［📅登録日：2025年12月01日］",
		},
		{
			name:       "詳細（d）でも連続していない利用者には「なし」と出す",
			infoOption: utils.InfoOption{ShowDetails: true},
			userDoc: repository.UserDoc{
				RegistrationDate: time.Date(2025, time.December, 1, 12, 0, 0, 0, jst),
			},
			expectedReplyMessage: "@テストユーザー さん ［⏱️本日の作業時間：0分］ ［📊累計作業時間：0分］［🏃連続日数：なし］" +
				"［⏱️デフォルト作業時間：なし］［🎨お気に入りカラー：なし］［📅登録日：2025年12月01日］",
		},
	}

	for _, tt := range showUserInfoTestCases {
		t.Run(tt.name, func(t *testing.T) {
			now := tt.now
			if now.IsZero() {
				now = fixedNow
			}
			mockDB := mock_myfirestore.NewMockRepository(ctrl)
			mockFirestoreClient := mock_myfirestore.NewMockDBClient(ctrl)
			mockFirestoreClient.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).
				DoAndReturn(
					func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, opts ...firestore.TransactionOption) error {
						tx := &firestore.Transaction{}
						return f(ctx, tx)
					},
				).AnyTimes()
			mockDB.EXPECT().FirestoreClient().Return(mockFirestoreClient).AnyTimes()
			mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").Return(tt.userDoc, nil).AnyTimes()
			if tt.currentSeatDoc != nil {
				mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", false).Return(*tt.currentSeatDoc, nil).AnyTimes()
			} else {
				mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", false).Return(repository.SeatDoc{}, status.Errorf(codes.NotFound, "")).AnyTimes()
			}
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", true).Return(repository.SeatDoc{}, status.Errorf(codes.NotFound, "")).AnyTimes()
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), tt.expectedReplyMessage).Return(nil).Times(1)

			app := WorkspaceApp{
				Repository:               mockDB,
				LiveChatBot:              mockLiveChatBot,
				alertOwnerBot:            moderatorbot.DummyMessageBot{},
				ProcessedUserID:          "test_user_id",
				ProcessedUserDisplayName: "テストユーザー",
				nowFunc:                  func() time.Time { return now },
			}

			if err := i18n.LoadLocaleFolderFS(); err != nil {
				panic(fmt.Errorf("in LoadLocaleFolderFS(): %w", err))
			}

			err := app.ShowUserInfo(context.Background(), &tt.infoOption)
			assert.Nil(t, err)
		})
	}
}

// ランク機能は終了した。!rank は何も書き換えず、終了の案内だけを返す。
// ユーザーの文書の読み書きや席の更新は、モックに登録していないので、呼ばれればテストが失敗する。
func TestSystem_Rank_RepliesOnlyThatTheFeatureEnded(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockDB := mock_myfirestore.NewMockRepository(ctrl)
	mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	mockLiveChatBot.EXPECT().PostMessage(gomock.Any(),
		"@テストユーザー さん、ランク機能は終了しました。席の色は累計作業時間で変わり、1000時間ごとに★が増えます⭐").Return(nil).Times(1)

	app := WorkspaceApp{
		Repository:               mockDB,
		LiveChatBot:              mockLiveChatBot,
		alertOwnerBot:            moderatorbot.DummyMessageBot{},
		ProcessedUserID:          "test_user_id",
		ProcessedUserDisplayName: "テストユーザー",
	}
	if err := i18n.LoadLocaleFolderFS(); err != nil {
		panic(fmt.Errorf("in LoadLocaleFolderFS(): %w", err))
	}
	assert.Nil(t, app.executeCommand(context.Background(), &utils.CommandDetails{CommandType: utils.Rank}, "!rank"))
}
