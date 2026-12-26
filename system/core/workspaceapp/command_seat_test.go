package workspaceapp

import (
	"context"
	"fmt"
	"sort"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	"app.modules/core/moderatorbot"
	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/studyspaceerror"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

func inCommandForStreakTest() utils.CommandDetails {
	return utils.CommandDetails{
		CommandType: utils.In,
		InOption: utils.InOption{
			IsSeatIDSet: true,
			SeatID:      1,
			MinWorkOrderOption: &utils.MinWorkOrderOption{
				IsWorkNameSet:    true,
				IsDurationMinSet: true,
				DurationMin:      30,
				WorkName:         "テスト作業",
			},
		},
	}
}

func TestSystem_In(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())

	inTestCases := []struct {
		name                          string
		constantsConfig               repository.ConstantsConfigDoc
		commandDetails                utils.CommandDetails
		userIsMember                  bool
		targetSeatDoc                 *repository.SeatDoc
		currentSeatOfUserIsMemberSeat bool
		currentSeatOfUser             *repository.SeatDoc
		currentSeatDeleted            bool
		seatMoved                     bool
		expectedReplyMessage          string
		// userDoc は、指定したときだけ ReadUser の結果に使う（既定は、入室したことがあり、連続中でない利用者）。
		userDoc *repository.UserDoc
		// streakStartWrites は、指定したときだけ、連続の状態（連続中か、その開始日）を書く回数を検証する。
		streakStartWrites *int
	}{
		{
			name: "一般席入室",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats: 10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.In,
				InOption: utils.InOption{
					IsSeatIDSet: true,
					SeatID:      1,
					MinWorkOrderOption: &utils.MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						DurationMin:      30,
						WorkName:         "テスト作業",
					},
					IsMemberSeat: false,
				},
			},
			userIsMember:         false,
			targetSeatDoc:        nil,
			expectedReplyMessage: "@テストユーザー さんが作業を始めました🔥（作業内容：\"テスト作業\"、最大30分、1番席）",
		},
		{
			name: "メンバー席入室",
			constantsConfig: repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MemberMaxSeats:           10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.In,
				InOption: utils.InOption{
					IsSeatIDSet: true,
					SeatID:      1,
					MinWorkOrderOption: &utils.MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						DurationMin:      30,
						WorkName:         "テスト作業",
					},
					IsMemberSeat: true,
				},
			},
			userIsMember:         true,
			targetSeatDoc:        nil,
			expectedReplyMessage: "@テストユーザー さんが作業を始めました🔥（作業内容：\"テスト作業\"、最大30分、VIP1番席）",
		},
		{
			name: "メンバー以外はメンバー席に入室できない",
			constantsConfig: repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MemberMaxSeats:           10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.In,
				InOption: utils.InOption{
					IsSeatIDSet: true,
					SeatID:      1,
					MinWorkOrderOption: &utils.MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						DurationMin:      30,
						WorkName:         "テスト作業",
					},
					IsMemberSeat: true,
				},
			},
			userIsMember:         false,
			targetSeatDoc:        nil,
			expectedReplyMessage: "@テストユーザー さん、メンバー限定席に座るには、メンバー登録が必要です🍀",
		},
		{
			name: "一般席：座席指定なし",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats: 1,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.In,
				InOption: utils.InOption{
					IsSeatIDSet:        false,
					MinWorkOrderOption: &utils.MinWorkOrderOption{},
					IsMemberSeat:       false,
				},
			},
			userIsMember:         false,
			targetSeatDoc:        nil,
			expectedReplyMessage: "@テストユーザー さんが作業を始めました🔥（最大100分、1番席）",
		},
		{
			name: "一般席：指定した座席が空いていない",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats: 10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.In,
				InOption: utils.InOption{
					IsSeatIDSet: true,
					SeatID:      1,
				},
			},
			userIsMember: false,
			targetSeatDoc: &repository.SeatDoc{
				SeatID: 1,
				UserID: "test_user_id",
			},
			expectedReplyMessage: "@テストユーザー さん、その番号の席は今は使えません。他の空いている席を選ぶか、「!in」で席を指定せずに入室してください🪑",
		},
		{
			name: "一般席：座席が存在しない",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats: 10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.In,
				InOption: utils.InOption{
					IsSeatIDSet:        true,
					MinWorkOrderOption: &utils.MinWorkOrderOption{},
					SeatID:             999,
				},
			},
			userIsMember:         false,
			targetSeatDoc:        nil,
			expectedReplyMessage: "@テストユーザー さん、その番号の席は今は使えません。他の空いている席を選ぶか、「!in」で席を指定せずに入室してください🪑",
		},
		{
			name: "メンバー席：座席指定なし",
			constantsConfig: repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MemberMaxSeats:           1,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.In,
				InOption: utils.InOption{
					IsSeatIDSet:        false,
					MinWorkOrderOption: &utils.MinWorkOrderOption{},
					IsMemberSeat:       true,
				},
			},
			userIsMember:         true,
			targetSeatDoc:        nil,
			expectedReplyMessage: "@テストユーザー さんが作業を始めました🔥（最大100分、VIP1番席）",
		},
		{
			name: "一般席入室：すでに入室中",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats: 10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.In,
				InOption: utils.InOption{
					IsSeatIDSet:        false,
					MinWorkOrderOption: &utils.MinWorkOrderOption{},
					IsMemberSeat:       false,
				},
			},
			userIsMember: false,
			currentSeatOfUser: &repository.SeatDoc{
				SeatID: 1,
				UserID: "test_user_id",
				State:  repository.WorkState,
				Until:  fixedNow.Add(time.Hour),
			},
			expectedReplyMessage: "@テストユーザー さんは1番席に座っています🪑",
		},
		{
			name: "メンバー席入室：すでに入室中",
			constantsConfig: repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MemberMaxSeats:           10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.In,
				InOption: utils.InOption{
					IsMemberSeat:       true,
					MinWorkOrderOption: &utils.MinWorkOrderOption{},
				},
			},
			userIsMember:                  true,
			currentSeatOfUserIsMemberSeat: true,
			currentSeatOfUser: &repository.SeatDoc{
				SeatID: 1,
				UserID: "test_user_id",
				State:  repository.WorkState,
				Until:  fixedNow.Add(time.Hour),
			},
			expectedReplyMessage: "@テストユーザー さんはVIP1番席に座っています🪑",
		},
		{
			name: "一般席入室：すでにメンバー席に入室中なので席移動",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats:                 10,
				YoutubeMembershipEnabled: true,
				MemberMaxSeats:           10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.In,
				InOption: utils.InOption{
					IsSeatIDSet:        true,
					IsMemberSeat:       false,
					SeatID:             1,
					MinWorkOrderOption: &utils.MinWorkOrderOption{},
				},
			},
			userIsMember:                  false,
			currentSeatOfUserIsMemberSeat: true,
			currentSeatOfUser: &repository.SeatDoc{
				SeatID:                  1,
				UserID:                  "test_user_id",
				State:                   repository.WorkState,
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(time.Hour),
			},
			currentSeatDeleted:   true,
			seatMoved:            true,
			expectedReplyMessage: "@テストユーザー さんが席を移動しました🚶 VIP1→1番席 +10分（あと60分で自動退室）",
		},
		{
			name: "空の作業名で入室",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats: 10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.In,
				InOption: utils.InOption{
					IsSeatIDSet:  true,
					IsMemberSeat: false,
					SeatID:       1,
					MinWorkOrderOption: &utils.MinWorkOrderOption{
						IsWorkNameSet:    true,
						WorkName:         "", // 空文字列で明示的に設定
						IsDurationMinSet: true,
						DurationMin:      60,
					},
				},
			},
			userIsMember:         false,
			currentSeatOfUser:    nil,
			currentSeatDeleted:   false,
			seatMoved:            false,
			expectedReplyMessage: "@テストユーザー さんが作業を始めました🔥（最大60分、1番席）",
		},
		{
			name:            "連続中の状態が残っていても、最後の活動が一昨日以前なら、入室で連続の開始日を置き直す",
			constantsConfig: repository.ConstantsConfigDoc{MaxSeats: 10},
			commandDetails:  inCommandForStreakTest(),
			userDoc: &repository.UserDoc{
				DefaultStudyMin:             100,
				IsContinuousActive:          true,
				CurrentActivityStateStarted: fixedNow.AddDate(0, 0, -6),
				LastEntered:                 fixedNow.AddDate(0, 0, -2).Add(-2 * time.Hour),
				LastExited:                  fixedNow.AddDate(0, 0, -2).Add(-time.Hour), // 一昨日の9:00
			},
			streakStartWrites:    new(1),
			expectedReplyMessage: "@テストユーザー さんが作業を始めました🔥（作業内容：\"テスト作業\"、最大30分、1番席）",
		},
		{
			name:            "連続中で、最後の活動が昨日なら、入室しても連続の開始日を残す",
			constantsConfig: repository.ConstantsConfigDoc{MaxSeats: 10},
			commandDetails:  inCommandForStreakTest(),
			userDoc: &repository.UserDoc{
				DefaultStudyMin:             100,
				IsContinuousActive:          true,
				CurrentActivityStateStarted: fixedNow.AddDate(0, 0, -6),
				LastEntered:                 fixedNow.AddDate(0, 0, -1).Add(-2 * time.Hour),
				LastExited:                  fixedNow.AddDate(0, 0, -1).Add(-time.Hour),
			},
			streakStartWrites:    new(0),
			expectedReplyMessage: "@テストユーザー さんが作業を始めました🔥（作業内容：\"テスト作業\"、最大30分、1番席）",
		},
		{
			name:                 "一度も入室したことがない利用者の入室には、退室の方法を足す",
			constantsConfig:      repository.ConstantsConfigDoc{MaxSeats: 10},
			commandDetails:       inCommandForStreakTest(),
			userDoc:              &repository.UserDoc{DefaultStudyMin: 100},
			expectedReplyMessage: "@テストユーザー さんが作業を始めました🔥（作業内容：\"テスト作業\"、最大30分、1番席）終わるときは「!out」で退室できます🚪",
		},
		{
			name: "一度も入室したことがない利用者がメンバー席に入室したときも、退室の方法を足す",
			constantsConfig: repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MemberMaxSeats:           1,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.In,
				InOption: utils.InOption{
					MinWorkOrderOption: &utils.MinWorkOrderOption{},
					IsMemberSeat:       true,
				},
			},
			userIsMember:         true,
			userDoc:              &repository.UserDoc{DefaultStudyMin: 100},
			expectedReplyMessage: "@テストユーザー さんが作業を始めました🔥（最大100分、VIP1番席）終わるときは「!out」で退室できます🚪",
		},
	}

	for _, tt := range inTestCases {
		t.Run(tt.name, func(t *testing.T) {
			mockDB := mock_repository.NewMockRepository(ctrl)
			if tt.commandDetails.InOption.IsSeatIDSet {
				var seatDoc repository.SeatDoc
				var seatErr error
				if tt.targetSeatDoc != nil {
					seatDoc = *tt.targetSeatDoc
					seatErr = nil
				} else {
					seatDoc = repository.SeatDoc{}
					seatErr = status.Errorf(codes.NotFound, "")
				}
				mockDB.EXPECT().ReadSeat(gomock.Any(), gomock.Any(), tt.commandDetails.InOption.SeatID, gomock.Any()).Return(seatDoc, seatErr).AnyTimes()
			}
			mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), gomock.Any()).Return(tt.constantsConfig, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatLimitsWHITEListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), "test_user_id", gomock.Any()).
				Return([]repository.SeatLimitDoc{}, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatLimitsBLACKListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), "test_user_id", gomock.Any()).
				Return([]repository.SeatLimitDoc{}, nil).AnyTimes()
			mockDB.EXPECT().GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]repository.UserActivityDoc{}, nil).AnyTimes()
			mockDB.EXPECT().GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]repository.UserActivityDoc{}, nil).AnyTimes()
			inUserDoc := repository.UserDoc{
				DefaultStudyMin:    100,
				RankVisible:        false,
				IsContinuousActive: false,
				LastEntered:        fixedNow.AddDate(0, 0, -7),
				LastExited:         fixedNow.AddDate(0, 0, -7).Add(time.Hour),
			}
			if tt.userDoc != nil {
				inUserDoc = *tt.userDoc
			}
			mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").Return(inUserDoc, nil).AnyTimes()
			if tt.currentSeatOfUser != nil {
				mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.currentSeatOfUserIsMemberSeat).
					Return(*tt.currentSeatOfUser, nil).AnyTimes()
				mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", !tt.currentSeatOfUserIsMemberSeat).
					Return(repository.SeatDoc{}, status.Errorf(codes.NotFound, "")).AnyTimes()
			} else {
				mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", gomock.Any()).
					Return(repository.SeatDoc{}, status.Errorf(codes.NotFound, "")).AnyTimes()
			}
			mockDB.EXPECT().CreateSeat(gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ *firestore.Transaction, seat repository.SeatDoc, _ bool) error {
					assert.Equal(t, utils.SeatAppearanceSchemaVersion, seat.Appearance.SchemaVersion)
					assert.NotEmpty(t, seat.Appearance.TopBarColor)
					assert.Equal(t, 1, seat.Appearance.Rank)
					if tt.seatMoved {
						assert.Zero(t, tt.currentSeatOfUser.Appearance.SchemaVersion, "move fixture must start as V1")
						assert.Equal(t, utils.ColorHours0To5, seat.Appearance.TopBarColor)
					}
					return nil
				}).AnyTimes()
			mockDB.EXPECT().UpdateUserLastEnteredDate(gomock.Any(), "test_user_id", gomock.Any()).Return(nil).AnyTimes()
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			if tt.streakStartWrites != nil {
				// 連続の開始日は入室時刻に置かれる。
				mockDB.EXPECT().UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(gomock.Any(), gomock.Any(), "test_user_id", true, fixedNow).Return(nil).Times(*tt.streakStartWrites)
			} else {
				mockDB.EXPECT().UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(gomock.Any(), gomock.Any(), "test_user_id", true, gomock.Any()).Return(nil).AnyTimes()
			}
			mockDB.EXPECT().ReadGeneralSeats(gomock.Any()).Return([]repository.SeatDoc{}, nil).AnyTimes()
			mockDB.EXPECT().ReadMemberSeats(gomock.Any()).Return([]repository.SeatDoc{}, nil).AnyTimes()
			mockDB.EXPECT().ReadWorkStateSegmentsBySessionID(gomock.Any(), gomock.Any()).Return([]repository.WorkSegmentDoc{}, nil).AnyTimes()
			mockFirestoreClient := mock_repository.NewMockDBClient(ctrl)
			mockFirestoreClient.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).
				DoAndReturn(
					func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, opts ...firestore.TransactionOption) error {
						tx := &firestore.Transaction{}
						return f(ctx, tx)
					},
				).AnyTimes()
			mockDB.EXPECT().FirestoreClient().Return(mockFirestoreClient).AnyTimes()
			if tt.currentSeatOfUser != nil && !tt.seatMoved {
				mockDB.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
			}
			if tt.currentSeatDeleted {
				mockDB.EXPECT().DeleteSeat(gomock.Any(), gomock.Any(), tt.currentSeatOfUser.SeatID, tt.currentSeatOfUserIsMemberSeat).Return(nil).Times(1)
				mockDB.EXPECT().UpdateUserLastExitedDate(gomock.Any(), "test_user_id", gomock.Any()).Return(nil).Times(1)
				mockDB.EXPECT().UpdateUserTotalTime(gomock.Any(), "test_user_id", gomock.Any(), gomock.Any()).Return(nil).Times(1)
				mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
			}

			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), tt.expectedReplyMessage).Return(nil).Times(1)

			app := WorkspaceApp{
				Configs: &Configs{
					Constants: tt.constantsConfig,
				},
				Repository:               mockDB,
				LiveChatBot:              mockLiveChatBot,
				alertOwnerBot:            moderatorbot.DummyMessageBot{},
				ProcessedUserID:          "test_user_id",
				ProcessedUserDisplayName: "テストユーザー",
				ProcessedUserIsMember:    tt.userIsMember,
				nowFunc:                  func() time.Time { return fixedNow },
			}
			if err := i18n.LoadLocaleFolderFS(); err != nil {
				panic(fmt.Errorf("in LoadLocaleFolderFS(): %w", err))
			}

			// テスト対象の関数を実行
			err := app.In(context.Background(), &tt.commandDetails.InOption)

			assert.Nil(t, err)
		})
	}
}

func TestSystem_In_RoomSwitchWithoutSeatID(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	menuItems := []repository.MenuDoc{
		{Code: "black-tea", Name: "紅茶"},
		{Code: "coffee", Name: "コーヒー"},
	}

	tests := []struct {
		name              string
		userIsMember      bool
		currentIsMember   bool
		targetIsMember    bool
		currentSeat       repository.SeatDoc
		workOrderOption   *utils.MinWorkOrderOption
		wantNewSeatID     int
		wantWorkName      string
		wantUntilExitMin  int
		wantMenuCode      string
		wantOrderRecorded bool
		wantReply         string
	}{
		{
			name:            "通常席在席中のメンバーが席番号なし/inでメンバー席へ移動（オプションなし）",
			userIsMember:    true,
			currentIsMember: false,
			targetIsMember:  true,
			currentSeat: repository.SeatDoc{
				SeatID:                  2,
				UserID:                  "test_user_id",
				SessionID:               "session-general-1",
				UserDisplayName:         "テストユーザー",
				WorkName:                "元の作業",
				MenuCode:                "coffee",
				State:                   repository.WorkState,
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(50 * time.Minute),
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentStateUntil:       fixedNow.Add(50 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
			},
			workOrderOption:  &utils.MinWorkOrderOption{},
			wantNewSeatID:    1,
			wantWorkName:     "元の作業",
			wantUntilExitMin: 50,
			wantMenuCode:     "coffee",
			wantReply:        "@テストユーザー さんが席を移動しました🚶 2→VIP1番席「元の作業」+10分（あと50分で自動退室）",
		},
		{
			name:            "通常席在席中のメンバーが席番号なし/in（work/min/order付き）でメンバー席へ移動",
			userIsMember:    true,
			currentIsMember: false,
			targetIsMember:  true,
			currentSeat: repository.SeatDoc{
				SeatID:                  2,
				UserID:                  "test_user_id",
				SessionID:               "session-general-2",
				UserDisplayName:         "テストユーザー",
				WorkName:                "元の作業",
				MenuCode:                "coffee",
				State:                   repository.WorkState,
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(50 * time.Minute),
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentStateUntil:       fixedNow.Add(50 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
			},
			workOrderOption: &utils.MinWorkOrderOption{
				IsWorkNameSet:    true,
				WorkName:         "英語",
				IsDurationMinSet: true,
				DurationMin:      45,
				IsOrderSet:       true,
				OrderNum:         1,
			},
			wantNewSeatID:     1,
			wantWorkName:      "英語",
			wantUntilExitMin:  45,
			wantMenuCode:      "black-tea",
			wantOrderRecorded: true,
			wantReply:         "@テストユーザー さんが席を移動しました🚶 2→VIP1番席「英語」+10分（あと45分で自動退室）紅茶の注文を受け付けました🍽（本日1回目）",
		},
		{
			name:            "メンバー席在席中のユーザーが席番号なし!inで通常席へ移動（オプションなし）",
			userIsMember:    true,
			currentIsMember: true,
			targetIsMember:  false,
			currentSeat: repository.SeatDoc{
				SeatID:                  2,
				UserID:                  "test_user_id",
				SessionID:               "session-member-1",
				UserDisplayName:         "テストユーザー",
				WorkName:                "読書",
				MenuCode:                "coffee",
				State:                   repository.WorkState,
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(50 * time.Minute),
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentStateUntil:       fixedNow.Add(50 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
			},
			workOrderOption:  &utils.MinWorkOrderOption{},
			wantNewSeatID:    1,
			wantWorkName:     "読書",
			wantUntilExitMin: 50,
			wantMenuCode:     "coffee",
			wantReply:        "@テストユーザー さんが席を移動しました🚶 VIP2→1番席「読書」+10分（あと50分で自動退室）",
		},
		{
			name:            "メンバー席在席中のユーザーが席番号なし!in（work/min/order付き）で通常席へ移動",
			userIsMember:    true,
			currentIsMember: true,
			targetIsMember:  false,
			currentSeat: repository.SeatDoc{
				SeatID:                  2,
				UserID:                  "test_user_id",
				SessionID:               "session-member-2",
				UserDisplayName:         "テストユーザー",
				WorkName:                "読書",
				MenuCode:                "coffee",
				State:                   repository.WorkState,
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(50 * time.Minute),
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentStateUntil:       fixedNow.Add(50 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
			},
			workOrderOption: &utils.MinWorkOrderOption{
				IsWorkNameSet:    true,
				WorkName:         "数学",
				IsDurationMinSet: true,
				DurationMin:      30,
				IsOrderSet:       true,
				OrderNum:         1,
			},
			wantNewSeatID:     1,
			wantWorkName:      "数学",
			wantUntilExitMin:  30,
			wantMenuCode:      "black-tea",
			wantOrderRecorded: true,
			wantReply:         "@テストユーザー さんが席を移動しました🚶 VIP2→1番席「数学」+10分（あと30分で自動退室）紅茶の注文を受け付けました🍽（本日1回目）",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			constants := repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MaxSeats:                 1,
				MemberMaxSeats:           1,
				MaxDailyOrderCount:       5,
				DefaultWorkTimeMin:       120,
			}

			mockDB := mock_repository.NewMockRepository(ctrl)
			mockDB.EXPECT().FirestoreClient().Return(newSingleAttemptDBClient(ctrl)).AnyTimes()
			mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), gomock.Any()).Return(constants, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.currentIsMember).Return(tt.currentSeat, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", !tt.currentIsMember).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
			if tt.targetIsMember {
				mockDB.EXPECT().ReadMemberSeats(gomock.Any()).Return([]repository.SeatDoc{}, nil).Times(1)
			} else {
				mockDB.EXPECT().ReadGeneralSeats(gomock.Any()).Return([]repository.SeatDoc{}, nil).Times(1)
			}
			mockDB.EXPECT().ReadSeatLimitsWHITEListWithSeatIDAndUserID(gomock.Any(), tt.wantNewSeatID, "test_user_id", tt.targetIsMember).Return(nil, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatLimitsBLACKListWithSeatIDAndUserID(gomock.Any(), tt.wantNewSeatID, "test_user_id", tt.targetIsMember).Return(nil, nil).AnyTimes()
			mockDB.EXPECT().GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), "test_user_id", tt.wantNewSeatID, tt.targetIsMember).Return(nil, nil).AnyTimes()
			mockDB.EXPECT().GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), "test_user_id", tt.wantNewSeatID, tt.targetIsMember).Return(nil, nil).AnyTimes()
			mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").Return(repository.UserDoc{
				DefaultStudyMin:    100,
				RankVisible:        false,
				IsContinuousActive: true,
			}, nil).AnyTimes()
			mockDB.EXPECT().ReadWorkStateSegmentsBySessionID(gomock.Any(), tt.currentSeat.SessionID).Return([]repository.WorkSegmentDoc{}, nil).Times(1)

			if tt.wantOrderRecorded {
				mockDB.EXPECT().CountUserOrdersOfTheDay(gomock.Any(), "test_user_id", fixedNow).Return(int64(0), nil).Times(1)
				mockDB.EXPECT().CreateOrderHistoryDoc(gomock.Any(), gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, _ *firestore.Transaction, doc repository.OrderHistoryDoc) error {
						assert.Equal(t, "test_user_id", doc.UserID)
						assert.Equal(t, tt.wantMenuCode, doc.MenuCode)
						assert.Equal(t, tt.wantNewSeatID, doc.SeatID)
						assert.Equal(t, tt.targetIsMember, doc.IsMemberSeat)
						assert.True(t, doc.OrderedAt.Equal(fixedNow))
						return nil
					}).Times(1)
			}

			mockDB.EXPECT().DeleteSeat(gomock.Any(), gomock.Any(), tt.currentSeat.SeatID, tt.currentIsMember).Return(nil).Times(1)
			mockDB.EXPECT().CreateSeat(gomock.Any(), gomock.Any(), tt.targetIsMember).
				DoAndReturn(func(_ *firestore.Transaction, seat repository.SeatDoc, isMember bool) error {
					assert.Equal(t, tt.wantNewSeatID, seat.SeatID)
					assert.Equal(t, tt.targetIsMember, isMember)
					assert.Equal(t, tt.wantWorkName, seat.WorkName)
					assert.Equal(t, tt.wantMenuCode, seat.MenuCode)
					assert.Equal(t, fixedNow.Add(time.Duration(tt.wantUntilExitMin)*time.Minute), seat.Until)
					return nil
				}).Times(1)
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(2)
			mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
			mockDB.EXPECT().UpdateUserLastExitedDate(gomock.Any(), "test_user_id", fixedNow).Return(nil).Times(1)
			mockDB.EXPECT().UpdateUserTotalTime(gomock.Any(), "test_user_id", gomock.Any(), gomock.Any()).Return(nil).Times(1)
			mockDB.EXPECT().UpdateUserLastEnteredDate(gomock.Any(), "test_user_id", fixedNow).Return(nil).Times(1)

			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), tt.wantReply).Return(nil).Times(1)

			app := WorkspaceApp{
				Configs:                  &Configs{Constants: constants},
				Repository:               mockDB,
				LiveChatBot:              mockLiveChatBot,
				alertOwnerBot:            moderatorbot.DummyMessageBot{},
				SortedMenuItems:          menuItems,
				ProcessedUserID:          "test_user_id",
				ProcessedUserDisplayName: "テストユーザー",
				ProcessedUserIsMember:    tt.userIsMember,
				nowFunc:                  func() time.Time { return fixedNow },
			}

			inOption := utils.InOption{
				IsSeatIDSet:        false,
				IsMemberSeat:       tt.targetIsMember,
				MinWorkOrderOption: tt.workOrderOption,
			}
			require.NoError(t, app.In(context.Background(), &inOption))
			assert.False(t, inOption.IsSeatIDSet)
			assert.Zero(t, inOption.SeatID)
		})
	}
}

func TestSystem_In_NonMemberInGeneralSeatRejectedForMemberRoom(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	ctrl := gomock.NewController(t)

	// 非メンバーの /in はトランザクション開始前に拒否されるため、DB への読み書きは一切発生しない。
	mockDB := mock_repository.NewMockRepository(ctrl)
	mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), "@テストユーザー さん、メンバー限定席に座るには、メンバー登録が必要です🍀").Return(nil).Times(1)

	app := WorkspaceApp{
		Configs: &Configs{
			Constants: repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MaxSeats:                 10,
				MemberMaxSeats:           10,
			},
		},
		Repository:               mockDB,
		LiveChatBot:              mockLiveChatBot,
		alertOwnerBot:            moderatorbot.DummyMessageBot{},
		ProcessedUserID:          "test_user_id",
		ProcessedUserDisplayName: "テストユーザー",
		ProcessedUserIsMember:    false,
	}

	inOption := utils.InOption{
		IsSeatIDSet:        false,
		IsMemberSeat:       true,
		MinWorkOrderOption: &utils.MinWorkOrderOption{},
	}
	require.NoError(t, app.In(context.Background(), &inOption))
}

func TestSystem_In_SameRoomWithoutSeatIDStaysAndRecordsCurrentSeatOrder(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	menuItems := []repository.MenuDoc{
		{Code: "black-tea", Name: "紅茶"},
	}

	tests := []struct {
		name         string
		isMemberSeat bool
		userIsMember bool
		seatID       int
		wantReply    string
	}{
		{
			name:         "通常席で席指定なし!inは移動せず現在席でオプション更新と注文記録を行う",
			isMemberSeat: false,
			userIsMember: false,
			seatID:       1,
			wantReply:    "@テストユーザー さんは1番席に座っています🪑作業内容を\"新作業\"に更新しました✍️（1番席）紅茶の注文を受け付けました🍽（本日1回目）",
		},
		{
			name:         "メンバー席で席指定なし/inは移動せず現在席でオプション更新と注文記録を行う",
			isMemberSeat: true,
			userIsMember: true,
			seatID:       1,
			wantReply:    "@テストユーザー さんはVIP1番席に座っています🪑作業内容を\"新作業\"に更新しました✍️（VIP1番席）紅茶の注文を受け付けました🍽（本日1回目）",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			constants := repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MaxSeats:                 1,
				MemberMaxSeats:           1,
				MaxDailyOrderCount:       5,
				DefaultWorkTimeMin:       120,
			}
			currentSeat := repository.SeatDoc{
				SeatID:                  tt.seatID,
				UserID:                  "test_user_id",
				SessionID:               "session-stay",
				UserDisplayName:         "テストユーザー",
				WorkName:                "元の作業",
				State:                   repository.WorkState,
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(50 * time.Minute),
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentStateUntil:       fixedNow.Add(50 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
			}

			mockDB := mock_repository.NewMockRepository(ctrl)
			mockDB.EXPECT().FirestoreClient().Return(newSingleAttemptDBClient(ctrl)).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.isMemberSeat).Return(currentSeat, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", !tt.isMemberSeat).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
			mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").Return(repository.UserDoc{DefaultStudyMin: 100}, nil).AnyTimes()
			mockDB.EXPECT().CountUserOrdersOfTheDay(gomock.Any(), "test_user_id", fixedNow).Return(int64(0), nil).Times(1)
			mockDB.EXPECT().CreateOrderHistoryDoc(gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, _ *firestore.Transaction, doc repository.OrderHistoryDoc) error {
					assert.Equal(t, tt.seatID, doc.SeatID, "席移動しない場合は現在着席中の席番号を記録する")
					assert.Equal(t, tt.isMemberSeat, doc.IsMemberSeat)
					assert.Equal(t, "black-tea", doc.MenuCode)
					return nil
				}).Times(1)
			mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
			mockDB.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), tt.isMemberSeat).
				DoAndReturn(func(_ context.Context, _ *firestore.Transaction, seat repository.SeatDoc, isMember bool) error {
					assert.Equal(t, tt.seatID, seat.SeatID)
					assert.Equal(t, "新作業", seat.WorkName)
					assert.Equal(t, "black-tea", seat.MenuCode)
					return nil
				}).Times(1)

			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), tt.wantReply).Return(nil).Times(1)

			app := WorkspaceApp{
				Configs:                  &Configs{Constants: constants},
				Repository:               mockDB,
				LiveChatBot:              mockLiveChatBot,
				alertOwnerBot:            moderatorbot.DummyMessageBot{},
				SortedMenuItems:          menuItems,
				ProcessedUserID:          "test_user_id",
				ProcessedUserDisplayName: "テストユーザー",
				ProcessedUserIsMember:    tt.userIsMember,
				nowFunc:                  func() time.Time { return fixedNow },
			}

			inOption := utils.InOption{
				IsSeatIDSet:  false,
				IsMemberSeat: tt.isMemberSeat,
				MinWorkOrderOption: &utils.MinWorkOrderOption{
					IsWorkNameSet: true,
					WorkName:      "新作業",
					IsOrderSet:    true,
					OrderNum:      1,
				},
			}
			require.NoError(t, app.In(context.Background(), &inOption))
		})
	}
}

func TestSystem_In_RoomSwitchWithoutSeatID_MemberRoomFullKeepsCurrentSeat(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	ctrl := gomock.NewController(t)
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())

	constants := repository.ConstantsConfigDoc{
		YoutubeMembershipEnabled: true,
		MaxSeats:                 5,
		MemberMaxSeats:           1,
	}
	currentSeat := repository.SeatDoc{
		SeatID:                  2,
		UserID:                  "test_user_id",
		SessionID:               "session-general-full",
		State:                   repository.WorkState,
		EnteredAt:               fixedNow.Add(-10 * time.Minute),
		Until:                   fixedNow.Add(50 * time.Minute),
		CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
		CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
	}

	mockDB := mock_repository.NewMockRepository(ctrl)
	mockDB.EXPECT().FirestoreClient().Return(newSingleAttemptDBClient(ctrl)).AnyTimes()
	mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", false).Return(currentSeat, nil).AnyTimes()
	mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", true).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
	mockDB.EXPECT().ReadMemberSeats(gomock.Any()).Return([]repository.SeatDoc{{SeatID: 1, UserID: "other_user"}}, nil).Times(1)
	mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), gomock.Any()).Return(constants, nil).Times(1)

	mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), "@テストユーザー さん、今は座れる席がありません🙏 しばらくしてから、もう一度お試しください").Return(nil).Times(1)

	app := WorkspaceApp{
		Configs:                  &Configs{Constants: constants},
		Repository:               mockDB,
		LiveChatBot:              mockLiveChatBot,
		alertOwnerBot:            moderatorbot.DummyMessageBot{},
		ProcessedUserID:          "test_user_id",
		ProcessedUserDisplayName: "テストユーザー",
		ProcessedUserIsMember:    true,
		nowFunc:                  func() time.Time { return fixedNow },
	}

	inOption := utils.InOption{
		IsSeatIDSet:        false,
		IsMemberSeat:       true,
		MinWorkOrderOption: &utils.MinWorkOrderOption{},
	}
	err := app.In(context.Background(), &inOption)
	require.ErrorIs(t, err, studyspaceerror.ErrNoSeatAvailable)
}

func TestSystem_In_RoomSwitchWithoutSeatID_RetriedTransactionReresolvesWithoutMutatingOption(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	ctrl := gomock.NewController(t)
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())

	constants := repository.ConstantsConfigDoc{
		YoutubeMembershipEnabled: true,
		MaxSeats:                 5,
		MemberMaxSeats:           2,
		DefaultWorkTimeMin:       120,
	}
	currentSeat := repository.SeatDoc{
		SeatID:                  2,
		UserID:                  "test_user_id",
		SessionID:               "session-retry",
		UserDisplayName:         "テストユーザー",
		WorkName:                "元の作業",
		State:                   repository.WorkState,
		EnteredAt:               fixedNow.Add(-10 * time.Minute),
		Until:                   fixedNow.Add(50 * time.Minute),
		CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
		CurrentStateUntil:       fixedNow.Add(50 * time.Minute),
		CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
	}

	var attempt int
	mockDB := mock_repository.NewMockRepository(ctrl)
	mockDB.EXPECT().FirestoreClient().Return(retryingDBClient(ctrl, 2, &attempt)).AnyTimes()
	mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), gomock.Any()).Return(constants, nil).AnyTimes()
	mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", false).Return(currentSeat, nil).AnyTimes()
	mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", true).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
	// 1回目は VIP1 のみ空席、2回目は VIP1 が埋まり VIP2 のみ空席になる状況を模擬する。
	mockDB.EXPECT().ReadMemberSeats(gomock.Any()).DoAndReturn(func(context.Context) ([]repository.SeatDoc, error) {
		if attempt == 1 {
			return []repository.SeatDoc{{SeatID: 2, UserID: "other_user"}}, nil
		}
		return []repository.SeatDoc{{SeatID: 1, UserID: "other_user"}}, nil
	}).Times(2)
	mockDB.EXPECT().ReadSeatLimitsWHITEListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), "test_user_id", true).Return(nil, nil).AnyTimes()
	mockDB.EXPECT().ReadSeatLimitsBLACKListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), "test_user_id", true).Return(nil, nil).AnyTimes()
	mockDB.EXPECT().GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), "test_user_id", gomock.Any(), true).Return(nil, nil).AnyTimes()
	mockDB.EXPECT().GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), "test_user_id", gomock.Any(), true).Return(nil, nil).AnyTimes()
	mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").Return(repository.UserDoc{
		DefaultStudyMin:    100,
		IsContinuousActive: true,
	}, nil).AnyTimes()
	mockDB.EXPECT().ReadWorkStateSegmentsBySessionID(gomock.Any(), currentSeat.SessionID).Return([]repository.WorkSegmentDoc{}, nil).Times(2)
	mockDB.EXPECT().DeleteSeat(gomock.Any(), gomock.Any(), currentSeat.SeatID, false).Return(nil).Times(2)
	var createdSeatIDs []int
	mockDB.EXPECT().CreateSeat(gomock.Any(), gomock.Any(), true).
		DoAndReturn(func(_ *firestore.Transaction, seat repository.SeatDoc, _ bool) error {
			createdSeatIDs = append(createdSeatIDs, seat.SeatID)
			return nil
		}).Times(2)
	mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(2)
	mockDB.EXPECT().UpdateUserLastExitedDate(gomock.Any(), "test_user_id", fixedNow).Return(nil).Times(2)
	mockDB.EXPECT().UpdateUserTotalTime(gomock.Any(), "test_user_id", gomock.Any(), gomock.Any()).Return(nil).Times(2)
	mockDB.EXPECT().UpdateUserLastEnteredDate(gomock.Any(), "test_user_id", fixedNow).Return(nil).Times(2)

	mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), "@テストユーザー さんが席を移動しました🚶 2→VIP2番席「元の作業」+10分（あと50分で自動退室）").Return(nil).Times(1)

	app := WorkspaceApp{
		Configs:                  &Configs{Constants: constants},
		Repository:               mockDB,
		LiveChatBot:              mockLiveChatBot,
		alertOwnerBot:            moderatorbot.DummyMessageBot{},
		ProcessedUserID:          "test_user_id",
		ProcessedUserDisplayName: "テストユーザー",
		ProcessedUserIsMember:    true,
		nowFunc:                  func() time.Time { return fixedNow },
	}

	inOption := utils.InOption{
		IsSeatIDSet:        false,
		IsMemberSeat:       true,
		MinWorkOrderOption: &utils.MinWorkOrderOption{},
	}
	require.NoError(t, app.In(context.Background(), &inOption))
	assert.Equal(t, []int{1, 2}, createdSeatIDs, "リトライごとに移動先空席を選び直す")
	assert.False(t, inOption.IsSeatIDSet)
	assert.Zero(t, inOption.SeatID)
	assert.False(t, inOption.MinWorkOrderOption.IsDurationMinSet)
	assert.Zero(t, inOption.MinWorkOrderOption.DurationMin)
}

// 同一ルーム種別で自分が座っている席番号を指定した /in・!in は席移動せず、
// 指定されたオプション（work/min/order）のみを現在席で更新する。
// 自席に対する空席確認・入室制限確認・空席探索はスキップされるため、
// ReadSystemConstantsConfig・席制限リスト・活動履歴の期待をあえて設定しないことで、
// それらの読み出しが行われていないことを検証する（ReadSeat はトランザクション内の
// 現在席再照合のためだけに呼ばれる。仮に自席へ空席確認が走れば占有済みのため拒否され、
// このテストの更新成功自体が空席確認スキップを証明する）。
func TestSystem_In_SameRoomSameSeatIDStaysAndUpdates(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	menuItems := []repository.MenuDoc{
		{Code: "black-tea", Name: "紅茶"},
	}

	tests := []struct {
		name            string
		isMemberSeat    bool
		userIsMember    bool
		seatID          int
		state           repository.SeatState
		workOrderOption *utils.MinWorkOrderOption
		wantWorkName    string
		wantMenuCode    string
		wantReply       string
	}{
		{
			name:            "通常席：オプションなしで自席番号を指定すると同一席に留まる",
			isMemberSeat:    false,
			userIsMember:    false,
			seatID:          10,
			state:           repository.WorkState,
			workOrderOption: &utils.MinWorkOrderOption{},
			wantWorkName:    "元の作業",
			wantMenuCode:    "",
			wantReply:       "@テストユーザー さんは10番席に座っています🪑",
		},
		{
			name:         "通常席：自席番号にwork/minを指定して作業名と作業時間を更新",
			isMemberSeat: false,
			userIsMember: false,
			seatID:       10,
			state:        repository.WorkState,
			workOrderOption: &utils.MinWorkOrderOption{
				IsWorkNameSet:    true,
				WorkName:         "英語",
				IsDurationMinSet: true,
				DurationMin:      30,
			},
			wantWorkName: "英語",
			wantMenuCode: "",
			wantReply:    "@テストユーザー さんは10番席に座っています🪑作業内容を\"英語\"に更新しました✍️（10番席）入室時間を30分に変更しました。現在10分入室中、自動退室まで残り20分です⏱️",
		},
		{
			name:         "通常席：休憩中に自席番号にminを指定して休憩時間を更新",
			isMemberSeat: false,
			userIsMember: false,
			seatID:       10,
			state:        repository.BreakState,
			workOrderOption: &utils.MinWorkOrderOption{
				IsDurationMinSet: true,
				DurationMin:      15,
			},
			wantWorkName: "元の作業",
			wantMenuCode: "",
			wantReply:    "@テストユーザー さんは10番席に座っています🪑休憩時間を15分に変更しました。現在10分休憩中、作業再開まで残り5分です☕",
		},
		{
			name:         "通常席：自席番号にorderを指定して現在席の注文履歴を作成",
			isMemberSeat: false,
			userIsMember: false,
			seatID:       10,
			state:        repository.WorkState,
			workOrderOption: &utils.MinWorkOrderOption{
				IsOrderSet: true,
				OrderNum:   1,
			},
			wantWorkName: "元の作業",
			wantMenuCode: "black-tea",
			wantReply:    "@テストユーザー さんは10番席に座っています🪑紅茶の注文を受け付けました🍽（本日1回目）",
		},
		{
			name:         "通常席：自席番号にwork/min/orderを同時に指定して更新",
			isMemberSeat: false,
			userIsMember: false,
			seatID:       10,
			state:        repository.WorkState,
			workOrderOption: &utils.MinWorkOrderOption{
				IsWorkNameSet:    true,
				WorkName:         "数学",
				IsDurationMinSet: true,
				DurationMin:      45,
				IsOrderSet:       true,
				OrderNum:         1,
			},
			wantWorkName: "数学",
			wantMenuCode: "black-tea",
			wantReply:    "@テストユーザー さんは10番席に座っています🪑作業内容を\"数学\"に更新しました✍️（10番席）入室時間を45分に変更しました。現在10分入室中、自動退室まで残り35分です⏱️紅茶の注文を受け付けました🍽（本日1回目）",
		},
		{
			name:         "メンバー席：自席番号(/3 work)を指定して作業名を更新",
			isMemberSeat: true,
			userIsMember: true,
			seatID:       3,
			state:        repository.WorkState,
			workOrderOption: &utils.MinWorkOrderOption{
				IsWorkNameSet: true,
				WorkName:      "英語",
			},
			wantWorkName: "英語",
			wantMenuCode: "",
			wantReply:    "@テストユーザー さんはVIP3番席に座っています🪑作業内容を\"英語\"に更新しました✍️（VIP3番席）",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			constants := repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MaxSeats:                 10,
				MemberMaxSeats:           10,
				MaxWorkTimeMin:           360,
				MaxDailyOrderCount:       5,
				DefaultWorkTimeMin:       120,
			}
			currentSeat := repository.SeatDoc{
				SeatID:                  tt.seatID,
				UserID:                  "test_user_id",
				SessionID:               "session-same-seat",
				UserDisplayName:         "テストユーザー",
				WorkName:                "元の作業",
				State:                   tt.state,
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(50 * time.Minute),
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentStateUntil:       fixedNow.Add(50 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
			}

			mockDB := mock_repository.NewMockRepository(ctrl)
			mockDB.EXPECT().FirestoreClient().Return(newSingleAttemptDBClient(ctrl)).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.isMemberSeat).Return(currentSeat, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", !tt.isMemberSeat).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
			mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").Return(repository.UserDoc{DefaultStudyMin: 100}, nil).AnyTimes()
			if tt.workOrderOption.IsOrderSet {
				mockDB.EXPECT().CountUserOrdersOfTheDay(gomock.Any(), "test_user_id", fixedNow).Return(int64(0), nil).Times(1)
				mockDB.EXPECT().CreateOrderHistoryDoc(gomock.Any(), gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, _ *firestore.Transaction, doc repository.OrderHistoryDoc) error {
						assert.Equal(t, tt.seatID, doc.SeatID, "同一席留まりは現在着席中の席番号を記録する")
						assert.Equal(t, tt.isMemberSeat, doc.IsMemberSeat)
						assert.Equal(t, "black-tea", doc.MenuCode)
						return nil
					}).Times(1)
			}
			if tt.workOrderOption.IsWorkNameSet {
				mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
			}
			mockDB.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), tt.isMemberSeat).
				DoAndReturn(func(_ context.Context, _ *firestore.Transaction, seat repository.SeatDoc, _ bool) error {
					assert.Equal(t, tt.seatID, seat.SeatID)
					assert.Equal(t, tt.wantWorkName, seat.WorkName)
					assert.Equal(t, tt.wantMenuCode, seat.MenuCode)
					return nil
				}).Times(1)

			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), tt.wantReply).Return(nil).Times(1)

			app := WorkspaceApp{
				Configs:                  &Configs{Constants: constants},
				Repository:               mockDB,
				LiveChatBot:              mockLiveChatBot,
				alertOwnerBot:            moderatorbot.DummyMessageBot{},
				SortedMenuItems:          menuItems,
				ProcessedUserID:          "test_user_id",
				ProcessedUserDisplayName: "テストユーザー",
				ProcessedUserIsMember:    tt.userIsMember,
				nowFunc:                  func() time.Time { return fixedNow },
			}

			inOption := utils.InOption{
				IsSeatIDSet:        true,
				SeatID:             tt.seatID,
				IsMemberSeat:       tt.isMemberSeat,
				MinWorkOrderOption: tt.workOrderOption,
			}
			require.NoError(t, app.In(context.Background(), &inOption))
		})
	}
}

// 同一ルーム種別で他人が座っている席番号を指定した /in・!in は拒否され、現在席は維持される。
// 拒否時は空席確認の読み出ししか行わないため、席制限リスト・活動履歴・書き込み系の期待を設定しない。
func TestSystem_In_SameRoomOtherUserSeatIDRejected(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())

	tests := []struct {
		name         string
		isMemberSeat bool
		userIsMember bool
		seatID       int
		wantCommand  string // 席を指定せずに同じ種類の席へ入室するコマンド
	}{
		{
			name:         "通常席：他人が座っている席番号(!1)を指定して拒否",
			isMemberSeat: false,
			userIsMember: false,
			seatID:       1,
			wantCommand:  "!in",
		},
		{
			name:         "メンバー席：他人が座っている席番号(/1)を指定して拒否",
			isMemberSeat: true,
			userIsMember: true,
			seatID:       1,
			wantCommand:  "/in",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			currentSeat := repository.SeatDoc{
				SeatID:    2,
				UserID:    "test_user_id",
				State:     repository.WorkState,
				EnteredAt: fixedNow.Add(-10 * time.Minute),
			}

			mockDB := mock_repository.NewMockRepository(ctrl)
			mockDB.EXPECT().FirestoreClient().Return(newSingleAttemptDBClient(ctrl)).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.isMemberSeat).Return(currentSeat, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", !tt.isMemberSeat).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
			mockDB.EXPECT().ReadSeat(gomock.Any(), gomock.Any(), tt.seatID, tt.isMemberSeat).
				Return(repository.SeatDoc{SeatID: tt.seatID, UserID: "other_user_id"}, nil).Times(1)

			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().PostMessage(gomock.Any(),
				"@テストユーザー さん、その番号の席は今は使えません。他の空いている席を選ぶか、「"+tt.wantCommand+"」で席を指定せずに入室してください🪑").
				Return(nil).Times(1)

			app := WorkspaceApp{
				Configs: &Configs{
					Constants: repository.ConstantsConfigDoc{
						YoutubeMembershipEnabled: true,
						MaxSeats:                 10,
						MemberMaxSeats:           10,
					},
				},
				Repository:               mockDB,
				LiveChatBot:              mockLiveChatBot,
				alertOwnerBot:            moderatorbot.DummyMessageBot{},
				ProcessedUserID:          "test_user_id",
				ProcessedUserDisplayName: "テストユーザー",
				ProcessedUserIsMember:    tt.userIsMember,
				nowFunc:                  func() time.Time { return fixedNow },
			}

			inOption := utils.InOption{
				IsSeatIDSet:        true,
				SeatID:             tt.seatID,
				IsMemberSeat:       tt.isMemberSeat,
				MinWorkOrderOption: &utils.MinWorkOrderOption{},
			}
			require.NoError(t, app.In(context.Background(), &inOption))
		})
	}
}

// 入室中に、現在と異なるルーム種別の同番号、または同一ルーム種別の別番号を指定した場合は
// 空席確認と入室制限確認のうえ席移動する。
func TestSystem_In_DifferentSeatIDWhileSeatedMoves(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())

	tests := []struct {
		name            string
		userIsMember    bool
		currentIsMember bool
		targetIsMember  bool
		currentSeatID   int
		targetSeatID    int
		wantReply       string
	}{
		{
			name:            "通常席1番在席のメンバーがメンバー席の同番号(/1)を指定してVIP1へ席移動",
			userIsMember:    true,
			currentIsMember: false,
			targetIsMember:  true,
			currentSeatID:   1,
			targetSeatID:    1,
			wantReply:       "@テストユーザー さんが席を移動しました🚶 1→VIP1番席「元の作業」+10分（あと50分で自動退室）",
		},
		{
			name:            "メンバー席VIP1在席のユーザーが通常席の同番号(!1)を指定して1番席へ席移動",
			userIsMember:    true,
			currentIsMember: true,
			targetIsMember:  false,
			currentSeatID:   1,
			targetSeatID:    1,
			wantReply:       "@テストユーザー さんが席を移動しました🚶 VIP1→1番席「元の作業」+10分（あと50分で自動退室）",
		},
		{
			name:            "通常席1番在席のユーザーが同一ルームの別番号(!2)を指定して2番席へ席移動",
			userIsMember:    false,
			currentIsMember: false,
			targetIsMember:  false,
			currentSeatID:   1,
			targetSeatID:    2,
			wantReply:       "@テストユーザー さんが席を移動しました🚶 1→2番席「元の作業」+10分（あと50分で自動退室）",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			constants := repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MaxSeats:                 10,
				MemberMaxSeats:           10,
				MaxWorkTimeMin:           300,
				DefaultWorkTimeMin:       120,
			}
			currentSeat := repository.SeatDoc{
				SeatID:                  tt.currentSeatID,
				UserID:                  "test_user_id",
				SessionID:               "session-seat-move",
				UserDisplayName:         "テストユーザー",
				WorkName:                "元の作業",
				MenuCode:                "coffee",
				State:                   repository.WorkState,
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(50 * time.Minute),
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentStateUntil:       fixedNow.Add(50 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
			}

			mockDB := mock_repository.NewMockRepository(ctrl)
			mockDB.EXPECT().FirestoreClient().Return(newSingleAttemptDBClient(ctrl)).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.currentIsMember).Return(currentSeat, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", !tt.currentIsMember).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
			mockDB.EXPECT().ReadSeat(gomock.Any(), gomock.Any(), tt.targetSeatID, tt.targetIsMember).
				Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
			mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), gomock.Any()).Return(constants, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatLimitsWHITEListWithSeatIDAndUserID(gomock.Any(), tt.targetSeatID, "test_user_id", tt.targetIsMember).Return(nil, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatLimitsBLACKListWithSeatIDAndUserID(gomock.Any(), tt.targetSeatID, "test_user_id", tt.targetIsMember).Return(nil, nil).AnyTimes()
			mockDB.EXPECT().GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), "test_user_id", tt.targetSeatID, tt.targetIsMember).Return(nil, nil).AnyTimes()
			mockDB.EXPECT().GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), "test_user_id", tt.targetSeatID, tt.targetIsMember).Return(nil, nil).AnyTimes()
			mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").Return(repository.UserDoc{
				DefaultStudyMin:    100,
				IsContinuousActive: true,
			}, nil).AnyTimes()
			mockDB.EXPECT().ReadWorkStateSegmentsBySessionID(gomock.Any(), currentSeat.SessionID).Return([]repository.WorkSegmentDoc{}, nil).Times(1)
			mockDB.EXPECT().DeleteSeat(gomock.Any(), gomock.Any(), currentSeat.SeatID, tt.currentIsMember).Return(nil).Times(1)
			mockDB.EXPECT().CreateSeat(gomock.Any(), gomock.Any(), tt.targetIsMember).
				DoAndReturn(func(_ *firestore.Transaction, seat repository.SeatDoc, _ bool) error {
					assert.Equal(t, tt.targetSeatID, seat.SeatID)
					assert.Equal(t, "元の作業", seat.WorkName, "作業名未指定時は移動元の作業名を引き継ぐ")
					assert.True(t, seat.Until.Equal(fixedNow.Add(50*time.Minute)), "min未指定時は残り作業時間を引き継ぐ")
					return nil
				}).Times(1)
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(2)
			mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
			mockDB.EXPECT().UpdateUserLastExitedDate(gomock.Any(), "test_user_id", fixedNow).Return(nil).Times(1)
			mockDB.EXPECT().UpdateUserTotalTime(gomock.Any(), "test_user_id", gomock.Any(), gomock.Any()).Return(nil).Times(1)
			mockDB.EXPECT().UpdateUserLastEnteredDate(gomock.Any(), "test_user_id", fixedNow).Return(nil).Times(1)

			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), tt.wantReply).Return(nil).Times(1)

			app := WorkspaceApp{
				Configs:                  &Configs{Constants: constants},
				Repository:               mockDB,
				LiveChatBot:              mockLiveChatBot,
				alertOwnerBot:            moderatorbot.DummyMessageBot{},
				ProcessedUserID:          "test_user_id",
				ProcessedUserDisplayName: "テストユーザー",
				ProcessedUserIsMember:    tt.userIsMember,
				nowFunc:                  func() time.Time { return fixedNow },
			}

			inOption := utils.InOption{
				IsSeatIDSet:        true,
				SeatID:             tt.targetSeatID,
				IsMemberSeat:       tt.targetIsMember,
				MinWorkOrderOption: &utils.MinWorkOrderOption{},
			}
			require.NoError(t, app.In(context.Background(), &inOption))
		})
	}
}

func TestSystem_Out(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())

	outTestCases := []struct {
		name                 string
		constantsConfig      repository.ConstantsConfigDoc
		commandDetails       utils.CommandDetails
		userIsMember         bool
		expectedReplyMessage string
	}{
		{
			name: "一般席退室",
			commandDetails: utils.CommandDetails{
				CommandType: utils.Out,
			},
			expectedReplyMessage: "@テストユーザー さんが退室しました🚪（+ 0分、1番席）今日の合計 0分",
		},
		{
			name: "メンバー席退室",
			constantsConfig: repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Out,
			},
			userIsMember:         true,
			expectedReplyMessage: "@テストユーザー さんが退室しました🚪（+ 0分、VIP1番席）今日の合計 0分",
		},
	}

	for _, tt := range outTestCases {
		t.Run(tt.name, func(t *testing.T) {
			mockDB := mock_repository.NewMockRepository(ctrl)
			mockFirestoreClient := mock_repository.NewMockDBClient(ctrl)
			mockFirestoreClient.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).
				DoAndReturn(
					func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, opts ...firestore.TransactionOption) error {
						tx := &firestore.Transaction{}
						return f(ctx, tx)
					},
				).AnyTimes()
			mockDB.EXPECT().FirestoreClient().Return(mockFirestoreClient).AnyTimes()
			mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").Return(repository.UserDoc{}, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.userIsMember).Return(repository.SeatDoc{
				SeatID:                  1,
				UserID:                  "test_user_id",
				CurrentSegmentStartedAt: fixedNow.Add(-time.Hour), // 適当な値
			}, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", !tt.userIsMember).Return(repository.SeatDoc{}, status.Errorf(codes.NotFound, "")).AnyTimes()
			mockDB.EXPECT().ReadWorkStateSegmentsBySessionID(gomock.Any(), gomock.Any()).Return([]repository.WorkSegmentDoc{}, nil).Times(1)
			mockDB.EXPECT().DeleteSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			mockDB.EXPECT().UpdateUserLastExitedDate(gomock.Any(), "test_user_id", gomock.Any()).Return(nil).AnyTimes()
			mockDB.EXPECT().UpdateUserTotalTime(gomock.Any(), "test_user_id", gomock.Any(), gomock.Any()).Return(nil).Times(1)
			mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)

			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), tt.expectedReplyMessage).Return(nil).Times(1)

			app := WorkspaceApp{
				Repository:               mockDB,
				LiveChatBot:              mockLiveChatBot,
				alertOwnerBot:            moderatorbot.DummyMessageBot{},
				ProcessedUserID:          "test_user_id",
				ProcessedUserDisplayName: "テストユーザー",
				nowFunc:                  func() time.Time { return fixedNow },
			}

			if err := i18n.LoadLocaleFolderFS(); err != nil {
				panic(fmt.Errorf("in LoadLocaleFolderFS(): %w", err))
			}

			// テスト対象の関数を実行
			err := app.Out(context.Background())

			assert.Nil(t, err)
		})
	}
}

func TestSystem_ShowSeatInfo(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())

	showSeatInfoTestCases := []struct {
		name                 string
		constantsConfig      repository.ConstantsConfigDoc
		commandDetails       utils.CommandDetails
		userIsMember         bool
		currentSeatDoc       *repository.SeatDoc
		generalSeats         []repository.SeatDoc
		memberSeats          []repository.SeatDoc
		expectedReplyMessage string
	}{
		{
			name: "座席表示（退室時）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats: 10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Seat,
			},
			userIsMember:         false,
			currentSeatDoc:       nil,
			generalSeats:         []repository.SeatDoc{},
			memberSeats:          []repository.SeatDoc{},
			expectedReplyMessage: "@テストユーザー さんは入室していません。「!in」コマンドで入室しましょう！📝",
		},
		{
			name: "座席表示（一般席）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats: 10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Seat,
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                3,
				UserID:                "test_user_id",
				State:                 repository.WorkState,
				CurrentStateStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:             fixedNow.Add(-10 * time.Minute),
				Until:                 fixedNow.Add(90 * time.Minute),
			},
			generalSeats: []repository.SeatDoc{
				{
					SeatID: 3,
					UserID: "test_user_id",
					State:  repository.WorkState,
				},
			},
			memberSeats:          []repository.SeatDoc{},
			expectedReplyMessage: "@テストユーザー さんは3番席で作業中です💪現在10分入室中、作業時間は10分、自動退室まで残り90分です📊",
		},
		{
			name: "座席表示（メンバー席）",
			constantsConfig: repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MemberMaxSeats:           10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Seat,
			},
			userIsMember: true,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                3,
				UserID:                "test_user_id",
				State:                 repository.WorkState,
				CurrentStateStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:             fixedNow.Add(-10 * time.Minute),
				Until:                 fixedNow.Add(90 * time.Minute),
			},
			generalSeats: []repository.SeatDoc{},
			memberSeats: []repository.SeatDoc{
				{
					SeatID: 3,
					UserID: "test_user_id",
					State:  repository.WorkState,
				},
			},
			expectedReplyMessage: "@テストユーザー さんはVIP3番席で作業中です💪現在10分入室中、作業時間は10分、自動退室まで残り90分です📊",
		},
		{
			name: "座席表示（一般席：詳細あり）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats:       10,
				RecentRangeMin: 1440,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Seat,
				SeatOption: utils.SeatOption{
					ShowDetails: true,
				},
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                3,
				UserID:                "test_user_id",
				State:                 repository.WorkState,
				CurrentStateStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:             fixedNow.Add(-10 * time.Minute),
				Until:                 fixedNow.Add(90 * time.Minute),
			},
			generalSeats: []repository.SeatDoc{
				{
					SeatID: 3,
					UserID: "test_user_id",
					State:  repository.WorkState,
				},
			},
			memberSeats:          []repository.SeatDoc{},
			expectedReplyMessage: "@テストユーザー さんは3番席で作業中です💪現在10分入室中、作業時間は10分、自動退室まで残り90分です📊過去1440分間で3番席に合計0分着席しています🪑",
		},
	}

	for _, tt := range showSeatInfoTestCases {
		t.Run(tt.name, func(t *testing.T) {
			mockDB := mock_repository.NewMockRepository(ctrl)
			mockFirestoreClient := mock_repository.NewMockDBClient(ctrl)
			mockFirestoreClient.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).
				DoAndReturn(
					func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, opts ...firestore.TransactionOption) error {
						tx := &firestore.Transaction{}
						return f(ctx, tx)
					},
				).AnyTimes()
			mockDB.EXPECT().FirestoreClient().Return(mockFirestoreClient).AnyTimes()
			mockDB.EXPECT().ReadGeneralSeats(gomock.Any()).Return(tt.generalSeats, nil).AnyTimes()
			mockDB.EXPECT().ReadMemberSeats(gomock.Any()).Return(tt.memberSeats, nil).AnyTimes()
			mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").Return(repository.UserDoc{}, nil).AnyTimes()
			if tt.currentSeatDoc != nil {
				mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.userIsMember).Return(*tt.currentSeatDoc, nil).AnyTimes()
			} else {
				mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.userIsMember).Return(repository.SeatDoc{}, status.Errorf(codes.NotFound, "")).AnyTimes()
			}
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", !tt.userIsMember).Return(repository.SeatDoc{}, status.Errorf(codes.NotFound, "")).AnyTimes()
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			mockDB.EXPECT().GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]repository.UserActivityDoc{}, nil).AnyTimes()
			mockDB.EXPECT().GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]repository.UserActivityDoc{}, nil).AnyTimes()

			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), tt.expectedReplyMessage).Return(nil).Times(1)

			app := WorkspaceApp{
				Repository:               mockDB,
				LiveChatBot:              mockLiveChatBot,
				alertOwnerBot:            moderatorbot.DummyMessageBot{},
				ProcessedUserID:          "test_user_id",
				ProcessedUserDisplayName: "テストユーザー",
				Configs: &Configs{
					Constants: tt.constantsConfig,
				},
				nowFunc: func() time.Time { return fixedNow },
			}

			if err := i18n.LoadLocaleFolderFS(); err != nil {
				panic(fmt.Errorf("in LoadLocaleFolderFS(): %w", err))
			}

			// テスト対象の関数を実行
			err := app.ShowSeatInfo(context.Background(), &tt.commandDetails.SeatOption)

			assert.Nil(t, err)
		})
	}
}

func TestSystem_Change(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())

	changeTestCases := []struct {
		name                 string
		constantsConfig      repository.ConstantsConfigDoc
		commandDetails       utils.CommandDetails
		userIsMember         bool
		currentSeatDoc       *repository.SeatDoc
		expectedReplyMessage string
	}{
		{
			name: "作業内容・入室時間変更（一般席）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats:       10,
				MinWorkTimeMin: 5,
				MaxWorkTimeMin: 360,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Change,
				ChangeOption: utils.MinWorkOrderOption{
					IsWorkNameSet:    true,
					IsDurationMinSet: true,
					WorkName:         "テスト作業",
					DurationMin:      360,
				},
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  5,
				UserID:                  "test_user_id",
				State:                   repository.WorkState,
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(90 * time.Minute),
			},
			expectedReplyMessage: "@テストユーザー さん、作業内容を\"テスト作業\"に更新しました✍️（5番席）入室時間を360分に変更しました。現在10分入室中、自動退室まで残り350分です⏱️",
		},
		{
			name: "作業内容・入室時間変更（メンバー席）",
			constantsConfig: repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MemberMaxSeats:           10,
				MinWorkTimeMin:           5,
				MaxWorkTimeMin:           360,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Change,
				ChangeOption: utils.MinWorkOrderOption{
					IsWorkNameSet:    true,
					IsDurationMinSet: true,
					WorkName:         "テスト作業",
					DurationMin:      360,
				},
			},
			userIsMember: true,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  7,
				UserID:                  "test_user_id",
				State:                   repository.WorkState,
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(90 * time.Minute),
			},
			expectedReplyMessage: "@テストユーザー さん、作業内容を\"テスト作業\"に更新しました✍️（VIP7番席）入室時間を360分に変更しました。現在10分入室中、自動退室まで残り350分です⏱️",
		},
		{
			name: "作業名を空にクリア（WorkState）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats:       10,
				MinWorkTimeMin: 5,
				MaxWorkTimeMin: 360,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Change,
				ChangeOption: utils.MinWorkOrderOption{
					IsWorkNameSet:    true,
					IsDurationMinSet: false,
					WorkName:         "", // 空文字列で明示的にクリア
				},
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  5,
				UserID:                  "test_user_id",
				WorkName:                "既存の作業",
				State:                   repository.WorkState,
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(90 * time.Minute),
			},
			expectedReplyMessage: "@テストユーザー さん、作業内容をリセットしました🧹（5番席）",
		},
		{
			name: "休憩中に通常の作業名を空にクリア（BreakState）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats:       10,
				MinWorkTimeMin: 5,
				MaxWorkTimeMin: 360,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Change,
				ChangeOption: utils.MinWorkOrderOption{
					IsWorkNameSet:    true,
					IsDurationMinSet: false,
					WorkName:         "", // 空文字列で明示的にクリア
				},
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  5,
				UserID:                  "test_user_id",
				WorkName:                "既存の作業",
				State:                   repository.BreakState,
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(90 * time.Minute),
				CurrentStateUntil:       fixedNow.Add(20 * time.Minute),
			},
			expectedReplyMessage: "@テストユーザー さん、作業内容をリセットしました🧹（5番席）",
		},
	}

	for _, tt := range changeTestCases {
		t.Run(tt.name, func(t *testing.T) {
			mockDB := mock_repository.NewMockRepository(ctrl)
			mockFirestoreClient := mock_repository.NewMockDBClient(ctrl)
			mockFirestoreClient.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).
				DoAndReturn(
					func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, opts ...firestore.TransactionOption) error {
						tx := &firestore.Transaction{}
						return f(ctx, tx)
					},
				).AnyTimes()
			mockDB.EXPECT().FirestoreClient().Return(mockFirestoreClient).AnyTimes()
			mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").Return(repository.UserDoc{}, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.userIsMember).Return(*tt.currentSeatDoc, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", !tt.userIsMember).Return(repository.SeatDoc{}, status.Errorf(codes.NotFound, "")).AnyTimes()
			mockDB.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), tt.userIsMember).DoAndReturn(func(ctx context.Context, tx *firestore.Transaction, seat repository.SeatDoc, isMemberSeat bool) error {
				assert.Equal(t, tt.currentSeatDoc.SeatID, seat.SeatID)
				assert.Equal(t, tt.currentSeatDoc.UserID, seat.UserID)
				assert.Equal(t, tt.currentSeatDoc.Appearance.SchemaVersion, seat.Appearance.SchemaVersion)

				// 時間が指定されている場合のみ検証
				if tt.commandDetails.ChangeOption.IsDurationMinSet {
					assert.Equal(t, tt.commandDetails.ChangeOption.DurationMin, int(seat.Until.Sub(seat.EnteredAt).Minutes()))
				}

				// 作業名が指定されている場合のみ検証
				if tt.commandDetails.ChangeOption.IsWorkNameSet {
					assert.Equal(t, tt.commandDetails.ChangeOption.WorkName, seat.WorkName)
				}
				return nil
			}).Times(1)
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			if tt.commandDetails.ChangeOption.IsWorkNameSet {
				mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
			}

			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), tt.expectedReplyMessage).Return(nil).Times(1)

			app := WorkspaceApp{
				Repository:               mockDB,
				LiveChatBot:              mockLiveChatBot,
				alertOwnerBot:            moderatorbot.DummyMessageBot{},
				ProcessedUserID:          "test_user_id",
				ProcessedUserDisplayName: "テストユーザー",
				Configs: &Configs{
					Constants: tt.constantsConfig,
				},
				nowFunc: func() time.Time { return fixedNow },
			}

			if err := i18n.LoadLocaleFolderFS(); err != nil {
				panic(fmt.Errorf("in LoadLocaleFolderFS(): %w", err))
			}

			// テスト対象の関数を実行
			err := app.Change(context.Background(), &tt.commandDetails.ChangeOption)

			assert.Nil(t, err)
		})
	}
}

// 休憩の終了予定は自動退室予定（Until）を超えられない。
// 指定できない値では休憩時間の変更だけを見送って理由を案内し、同時に指定された変更は保存する。
// 案内する上限は、そのまま指定し直して受け付けられる値に限る。
func TestSystem_BreakDurationLimitedByAutoExit(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	menuItems := []repository.MenuDoc{{Code: "black-tea", Name: "紅茶"}}

	const (
		capText      = "休憩の終了予定が自動退室の予定時刻を超えるため変更できません。この休憩では最大%d分まで指定できます（自動退室まで残り%d分）☕"
		exitNearText = "自動退室の予定時刻が近いため、休憩時間は変更できません（自動退室まで残り%d分）☕"
		acceptedText = "休憩時間を%d分に変更しました。現在%d分休憩中、作業再開まで残り%d分です☕"
	)

	tests := []struct {
		name string
		// 休憩開始が現在よりどれだけ前か、自動退室予定が現在よりどれだけ後か
		breakStartedAgo time.Duration
		untilAfterNow   time.Duration
		requestedMin    int
		// 保存後の休憩時間（分）。0は休憩時間を変更しない（元の休憩終了予定のまま）
		wantBreakDurationMin int
		wantDurationText     string
		// In だけ案内が異なる場合の期待値。空なら wantDurationText と同じ
		wantInDurationText string
	}{
		{
			name:                 "休憩開始から自動退室までを1分超える指定は上限を案内して休憩時間だけ見送る",
			breakStartedAgo:      10 * time.Minute,
			untilAfterNow:        50 * time.Minute,
			requestedMin:         61,
			wantBreakDurationMin: 0,
			wantDurationText:     fmt.Sprintf(capText, 60, 50),
		},
		{
			name:                 "休憩の終了予定が自動退室予定ちょうどになる指定は受け付ける",
			breakStartedAgo:      10 * time.Minute,
			untilAfterNow:        50 * time.Minute,
			requestedMin:         60,
			wantBreakDurationMin: 60,
			wantDurationText:     fmt.Sprintf(acceptedText, 60, 10, 50),
		},
		{
			name:                 "自動退室予定が分の途中でも案内された上限はそのまま受け付けられる_案内",
			breakStartedAgo:      10 * time.Minute,
			untilAfterNow:        50*time.Minute + 30*time.Second,
			requestedMin:         61,
			wantBreakDurationMin: 0,
			wantDurationText:     fmt.Sprintf(capText, 60, 50),
		},
		{
			name:                 "自動退室予定が分の途中でも案内された上限はそのまま受け付けられる_指定し直し",
			breakStartedAgo:      10 * time.Minute,
			untilAfterNow:        50*time.Minute + 30*time.Second,
			requestedMin:         60,
			wantBreakDurationMin: 60,
			wantDurationText:     fmt.Sprintf(acceptedText, 60, 10, 50),
		},
		{
			name:                 "上限の分数が現在時刻より前の終了になる場合は数値を出さず変更できないと案内する",
			breakStartedAgo:      20*time.Minute + 15*time.Second,
			untilAfterNow:        15 * time.Second,
			requestedMin:         21,
			wantBreakDurationMin: 0,
			wantDurationText:     fmt.Sprintf(exitNearText, 0),
		},
		{
			name:                 "自動退室予定を過ぎている場合は数値を出さず変更できないと案内する",
			breakStartedAgo:      10 * time.Minute,
			untilAfterNow:        -time.Minute,
			requestedMin:         20,
			wantBreakDurationMin: 0,
			wantDurationText:     fmt.Sprintf(exitNearText, 0),
		},
		{
			name:                 "上限がコマンドの下限未満になる場合は数値を出さず変更できないと案内する",
			breakStartedAgo:      time.Minute,
			untilAfterNow:        2 * time.Minute,
			requestedMin:         10,
			wantBreakDurationMin: 0,
			wantDurationText:     fmt.Sprintf(exitNearText, 2),
		},
		{
			name:                 "下限はコマンドごとの入力範囲で判定する",
			breakStartedAgo:      time.Minute,
			untilAfterNow:        6 * time.Minute,
			requestedMin:         10,
			wantBreakDurationMin: 0,
			wantDurationText:     fmt.Sprintf(capText, 7, 6),
			wantInDurationText:   fmt.Sprintf(exitNearText, 6),
		},
	}

	newApp := func(t *testing.T, ctrl *gomock.Controller, seat repository.SeatDoc, wantReply string, wantBreakUntil time.Time, wantMenuCode string) WorkspaceApp {
		t.Helper()
		mockDB := mock_repository.NewMockRepository(ctrl)
		mockDB.EXPECT().FirestoreClient().Return(newSingleAttemptDBClient(ctrl)).AnyTimes()
		mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", false).Return(seat, nil).AnyTimes()
		mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", true).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
		mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").Return(repository.UserDoc{}, nil).AnyTimes()
		mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
		if wantMenuCode != "" {
			mockDB.EXPECT().CountUserOrdersOfTheDay(gomock.Any(), "test_user_id", fixedNow).Return(int64(0), nil).Times(1)
			mockDB.EXPECT().CreateOrderHistoryDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
		}
		mockDB.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), false).
			DoAndReturn(func(_ context.Context, _ *firestore.Transaction, updated repository.SeatDoc, _ bool) error {
				assert.Equal(t, "新作業", updated.WorkName, "同時に指定した作業名は保存される")
				assert.Equal(t, wantMenuCode, updated.MenuCode, "同時に指定した注文は保存される")
				assert.True(t, wantBreakUntil.Equal(updated.CurrentStateUntil), "休憩終了予定: want=%s got=%s", wantBreakUntil, updated.CurrentStateUntil)
				assert.True(t, seat.Until.Equal(updated.Until), "自動退室予定は延長しない")
				assert.False(t, updated.CurrentStateUntil.After(updated.Until), "BreakEndsBeforeExit")
				return nil
			}).Times(1)

		mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
		mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), wantReply).Return(nil).Times(1)

		return WorkspaceApp{
			Configs: &Configs{Constants: repository.ConstantsConfigDoc{
				MaxSeats:            1,
				MaxDailyOrderCount:  5,
				DefaultWorkTimeMin:  120,
				MinWorkTimeMin:      10,
				MaxWorkTimeMin:      360,
				MinBreakDurationMin: 5,
				MaxBreakDurationMin: 120,
			}},
			Repository:               mockDB,
			LiveChatBot:              mockLiveChatBot,
			alertOwnerBot:            moderatorbot.DummyMessageBot{},
			SortedMenuItems:          menuItems,
			ProcessedUserID:          "test_user_id",
			ProcessedUserDisplayName: "テストユーザー",
			nowFunc:                  func() time.Time { return fixedNow },
		}
	}

	for _, tt := range tests {
		seat := repository.SeatDoc{
			SeatID:                  1,
			UserID:                  "test_user_id",
			SessionID:               "session-break",
			UserDisplayName:         "テストユーザー",
			WorkName:                "元の作業",
			State:                   repository.BreakState,
			EnteredAt:               fixedNow.Add(-tt.breakStartedAgo - 20*time.Minute),
			Until:                   fixedNow.Add(tt.untilAfterNow),
			CurrentStateStartedAt:   fixedNow.Add(-tt.breakStartedAgo),
			CurrentStateUntil:       fixedNow.Add(min(-tt.breakStartedAgo+30*time.Minute, tt.untilAfterNow)),
			CurrentSegmentStartedAt: fixedNow.Add(-tt.breakStartedAgo),
		}
		wantBreakUntil := seat.CurrentStateUntil
		if tt.wantBreakDurationMin > 0 {
			wantBreakUntil = seat.CurrentStateStartedAt.Add(time.Duration(tt.wantBreakDurationMin) * time.Minute)
		}

		t.Run("In_"+tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			wantDurationText := tt.wantDurationText
			if tt.wantInDurationText != "" {
				wantDurationText = tt.wantInDurationText
			}
			wantReply := "@テストユーザー さんは1番席に座っています🪑作業内容を\"新作業\"に更新しました✍️（1番席）" +
				wantDurationText +
				"紅茶の注文を受け付けました🍽（本日1回目）"
			app := newApp(t, ctrl, seat, wantReply, wantBreakUntil, "black-tea")

			inOption := utils.InOption{
				IsSeatIDSet: false,
				MinWorkOrderOption: &utils.MinWorkOrderOption{
					IsWorkNameSet:    true,
					WorkName:         "新作業",
					IsDurationMinSet: true,
					DurationMin:      tt.requestedMin,
					IsOrderSet:       true,
					OrderNum:         1,
				},
			}
			require.NoError(t, app.In(context.Background(), &inOption))
		})

		t.Run("Change_"+tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			wantReply := "@テストユーザー さん、作業内容を\"新作業\"に更新しました✍️（1番席）" + tt.wantDurationText
			app := newApp(t, ctrl, seat, wantReply, wantBreakUntil, "")

			changeOption := utils.MinWorkOrderOption{
				IsWorkNameSet:    true,
				WorkName:         "新作業",
				IsDurationMinSet: true,
				DurationMin:      tt.requestedMin,
			}
			require.NoError(t, app.Change(context.Background(), &changeOption))
		})
	}
}

func TestMaxSettableBreakDurationMin(t *testing.T) {
	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	newSeat := func(startedAgo, untilAfter time.Duration) repository.SeatDoc {
		return repository.SeatDoc{
			CurrentStateStartedAt: now.Add(-startedAgo),
			Until:                 now.Add(untilAfter),
		}
	}

	tests := []struct {
		name     string
		seat     repository.SeatDoc
		minInput int
		maxInput int
		wantMax  int
		wantOK   bool
	}{
		{name: "自動退室予定までの分数が上限", seat: newSeat(10*time.Minute, 50*time.Minute), minInput: 5, maxInput: 120, wantMax: 60, wantOK: true},
		{name: "分の端数は切り捨てる", seat: newSeat(10*time.Minute, 50*time.Minute+59*time.Second), minInput: 5, maxInput: 120, wantMax: 60, wantOK: true},
		{name: "入力範囲の上限が自動退室予定より小さければ入力範囲の上限", seat: newSeat(10*time.Minute, 50*time.Minute), minInput: 5, maxInput: 45, wantMax: 45, wantOK: true},
		{name: "終了時刻が現在時刻ちょうどになる値は過ぎた時刻ではない", seat: newSeat(20*time.Minute, 30*time.Second), minInput: 5, maxInput: 120, wantMax: 20, wantOK: true},
		{name: "上限の終了時刻が現在時刻より前なら該当なし", seat: newSeat(20*time.Minute+15*time.Second, 15*time.Second), minInput: 5, maxInput: 120, wantOK: false},
		{name: "自動退室予定を過ぎていれば該当なし", seat: newSeat(10*time.Minute, -time.Minute), minInput: 5, maxInput: 120, wantOK: false},
		{name: "休憩開始より前に自動退室予定があれば該当なし", seat: newSeat(10*time.Minute, -20*time.Minute), minInput: 5, maxInput: 120, wantOK: false},
		{name: "上限が入力範囲の下限未満なら該当なし", seat: newSeat(time.Minute, 2*time.Minute), minInput: 5, maxInput: 120, wantOK: false},
		{name: "入力範囲の上限が0以下なら該当なし", seat: newSeat(10*time.Minute, 50*time.Minute), minInput: 0, maxInput: 0, wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := maxSettableBreakDurationMin(tt.seat, now, tt.minInput, tt.maxInput)

			assert.Equal(t, tt.wantOK, ok)
			if tt.wantOK {
				assert.Equal(t, tt.wantMax, got)
				// 案内する上限は、そのまま指定し直して受け付けられる
				end := tt.seat.CurrentStateStartedAt.Add(time.Duration(got) * time.Minute)
				assert.False(t, end.After(tt.seat.Until))
				assert.False(t, end.Before(now))
				assert.GreaterOrEqual(t, got, tt.minInput)
				assert.LessOrEqual(t, got, tt.maxInput)
			}
		})
	}
}

func TestSystem_More(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())

	moreTestCases := []struct {
		name                 string
		constantsConfig      repository.ConstantsConfigDoc
		commandDetails       utils.CommandDetails
		userIsMember         bool
		currentSeatDoc       *repository.SeatDoc
		expectedExtraTimeMin int
		expectedReplyMessage string
	}{
		{
			name: "作業時間延長（一般席）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats:       10,
				MinWorkTimeMin: 5,
				MaxWorkTimeMin: 360,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.More,
				MoreOption: utils.MoreOption{
					IsDurationMinSet: true,
					DurationMin:      30,
				},
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  5,
				UserID:                  "test_user_id",
				State:                   repository.WorkState,
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(90 * time.Minute),
			},
			expectedExtraTimeMin: 30,
			expectedReplyMessage: "@テストユーザー さん、自動退室までの時間を30分延長しました⏱️現在10分入室中、自動退室まで残り120分です⏳",
		},
		{
			name: "作業時間延長（メンバー席）",
			constantsConfig: repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MemberMaxSeats:           10,
				MinWorkTimeMin:           5,
				MaxWorkTimeMin:           360,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.More,
				MoreOption: utils.MoreOption{
					IsDurationMinSet: true,
					DurationMin:      30,
				},
			},
			userIsMember: true,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                7,
				UserID:                "test_user_id",
				State:                 repository.WorkState,
				CurrentStateStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:             fixedNow.Add(-10 * time.Minute),
				Until:                 fixedNow.Add(90 * time.Minute),
			},
			expectedExtraTimeMin: 30,
			expectedReplyMessage: "@テストユーザー さん、自動退室までの時間を30分延長しました⏱️現在10分入室中、自動退室まで残り120分です⏳",
		},
		{
			name: "作業時間延長（延長時間指定なし）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats:       10,
				MinWorkTimeMin: 5,
				MaxWorkTimeMin: 360,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.More,
				MoreOption: utils.MoreOption{
					IsDurationMinSet: false,
				},
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                5,
				UserID:                "test_user_id",
				State:                 repository.WorkState,
				CurrentStateStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:             fixedNow.Add(-10 * time.Minute),
				Until:                 fixedNow.Add(90 * time.Minute),
			},
			expectedExtraTimeMin: 270,
			expectedReplyMessage: "@テストユーザー さん、延長できる最大の時間に設定します⏱️自動退室までの時間を270分延長しました⏱️現在10分入室中、自動退室まで残り360分です⏳",
		},
		{
			name: "作業時間延長（最大値ちょうどでキャップなし）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats:       10,
				MinWorkTimeMin: 5,
				MaxWorkTimeMin: 360,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.More,
				MoreOption: utils.MoreOption{
					IsDurationMinSet: true,
					DurationMin:      270, // ちょうど360分になる延長
				},
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                5,
				UserID:                "test_user_id",
				State:                 repository.WorkState,
				CurrentStateStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:             fixedNow.Add(-10 * time.Minute),
				Until:                 fixedNow.Add(90 * time.Minute), // 90分残り
			},
			expectedExtraTimeMin: 270,
			expectedReplyMessage: "@テストユーザー さん、自動退室までの時間を270分延長しました⏱️現在10分入室中、自動退室まで残り360分です⏳",
		},
	}

	for _, tt := range moreTestCases {
		t.Run(tt.name, func(t *testing.T) {
			mockDB := mock_repository.NewMockRepository(ctrl)
			mockFirestoreClient := mock_repository.NewMockDBClient(ctrl)
			mockFirestoreClient.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).
				DoAndReturn(
					func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, opts ...firestore.TransactionOption) error {
						tx := &firestore.Transaction{}
						return f(ctx, tx)
					},
				).AnyTimes()
			mockDB.EXPECT().FirestoreClient().Return(mockFirestoreClient).AnyTimes()
			mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").Return(repository.UserDoc{}, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.userIsMember).Return(*tt.currentSeatDoc, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", !tt.userIsMember).Return(repository.SeatDoc{}, status.Errorf(codes.NotFound, "")).AnyTimes()
			mockDB.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), tt.userIsMember).DoAndReturn(func(ctx context.Context, tx *firestore.Transaction, seat repository.SeatDoc, isMemberSeat bool) error {
				assert.Equal(t, tt.currentSeatDoc.SeatID, seat.SeatID)
				assert.Equal(t, tt.currentSeatDoc.UserID, seat.UserID)

				expectedTime := tt.currentSeatDoc.Until.Add(time.Duration(tt.expectedExtraTimeMin) * time.Minute)
				assert.WithinDuration(t, expectedTime, seat.Until, 1*time.Second, "時間が1秒以内の誤差であること")

				assert.Equal(t, tt.currentSeatDoc.WorkName, seat.WorkName)
				return nil
			}).Times(1)
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), tt.expectedReplyMessage).Return(nil).Times(1)

			app := WorkspaceApp{
				Repository:               mockDB,
				LiveChatBot:              mockLiveChatBot,
				alertOwnerBot:            moderatorbot.DummyMessageBot{},
				ProcessedUserID:          "test_user_id",
				ProcessedUserDisplayName: "テストユーザー",
				Configs: &Configs{
					Constants: tt.constantsConfig,
				},
				nowFunc: func() time.Time { return fixedNow },
			}

			if err := i18n.LoadLocaleFolderFS(); err != nil {
				panic(fmt.Errorf("in LoadLocaleFolderFS(): %w", err))
			}

			// テスト対象の関数を実行
			err := app.More(context.Background(), &tt.commandDetails.MoreOption)

			assert.Nil(t, err)
		})
	}
}

func TestSystem_Break(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())

	breakTestCases := []struct {
		name                 string
		constantsConfig      repository.ConstantsConfigDoc
		commandDetails       utils.CommandDetails
		userIsMember         bool
		currentSeatDoc       *repository.SeatDoc
		expectedReplyMessage string
	}{
		{
			name: "休憩開始（一般席）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats:                10,
				DefaultBreakDurationMin: 30,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Break,
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  5,
				UserID:                  "test_user_id",
				State:                   repository.WorkState,
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(90 * time.Minute),
			},
			expectedReplyMessage: "@テストユーザー さんが休憩します☕（最大30分、5番席）",
		},
		{
			name: "休憩開始（メンバー席）",
			constantsConfig: repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MemberMaxSeats:           10,
				DefaultBreakDurationMin:  30,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Break,
			},
			userIsMember: true,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  7,
				UserID:                  "test_user_id",
				State:                   repository.WorkState,
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(90 * time.Minute),
			},
			expectedReplyMessage: "@テストユーザー さんが休憩します☕（最大30分、VIP7番席）",
		},
		{
			name: "休憩開始（一般席：休憩中）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats:                10,
				DefaultBreakDurationMin: 30,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Break,
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  5,
				UserID:                  "test_user_id",
				State:                   repository.BreakState,
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(90 * time.Minute),
			},
			expectedReplyMessage: "@テストユーザー さん、作業中のみ使えるコマンドです🙏",
		},
		{
			name: "休憩開始（一般席：休憩時間指定）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats:                10,
				DefaultBreakDurationMin: 30,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Break,
				BreakOption: utils.BreakOption{
					IsDurationMinSet: true,
					DurationMin:      20,
				},
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  5,
				UserID:                  "test_user_id",
				State:                   repository.WorkState,
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(90 * time.Minute),
			},
			expectedReplyMessage: "@テストユーザー さんが休憩します☕（最大20分、5番席）",
		},
	}

	for _, tt := range breakTestCases {
		t.Run(tt.name, func(t *testing.T) {
			mockDB := mock_repository.NewMockRepository(ctrl)
			mockFirestoreClient := mock_repository.NewMockDBClient(ctrl)
			mockFirestoreClient.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).
				DoAndReturn(
					func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, opts ...firestore.TransactionOption) error {
						tx := &firestore.Transaction{}
						return f(ctx, tx)
					},
				).AnyTimes()
			mockDB.EXPECT().FirestoreClient().Return(mockFirestoreClient).AnyTimes()
			mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").Return(repository.UserDoc{}, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.userIsMember).Return(*tt.currentSeatDoc, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", !tt.userIsMember).Return(repository.SeatDoc{}, status.Errorf(codes.NotFound, "")).AnyTimes()
			mockDB.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), tt.userIsMember).DoAndReturn(func(ctx context.Context, tx *firestore.Transaction, seat repository.SeatDoc, isMemberSeat bool) error {
				assert.Equal(t, tt.currentSeatDoc.SeatID, seat.SeatID)
				assert.Equal(t, tt.currentSeatDoc.UserID, seat.UserID)
				assert.Equal(t, repository.BreakState, seat.State)
				assert.Equal(t, tt.currentSeatDoc.WorkName, seat.WorkName)
				return nil
			}).MaxTimes(1)
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).MaxTimes(1)

			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), tt.expectedReplyMessage).Return(nil).Times(1)

			app := WorkspaceApp{
				Repository:               mockDB,
				LiveChatBot:              mockLiveChatBot,
				alertOwnerBot:            moderatorbot.DummyMessageBot{},
				ProcessedUserID:          "test_user_id",
				ProcessedUserDisplayName: "テストユーザー",
				Configs: &Configs{
					Constants: tt.constantsConfig,
				},
				nowFunc: func() time.Time { return fixedNow },
			}

			if err := i18n.LoadLocaleFolderFS(); err != nil {
				panic(fmt.Errorf("in LoadLocaleFolderFS(): %w", err))
			}

			// テスト対象の関数を実行
			err := app.Break(context.Background(), &tt.commandDetails.BreakOption)

			assert.Nil(t, err)
		})
	}
}

func TestSystem_Resume(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())

	resumeTestCases := []struct {
		name                 string
		constantsConfig      repository.ConstantsConfigDoc
		commandDetails       utils.CommandDetails
		userIsMember         bool
		currentSeatDoc       *repository.SeatDoc
		expectedReplyMessage string
	}{
		{
			name: "作業再開（一般席）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats: 10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Resume,
				ResumeOption: utils.WorkNameOption{
					IsWorkNameSet: false,
				},
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  5,
				UserID:                  "test_user_id",
				WorkName:                "既存作業",
				State:                   repository.BreakState,
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(90 * time.Minute),
			},
			expectedReplyMessage: "@テストユーザー さんが作業を再開します🔥（5番席、自動退室まで90分）",
		},
		{
			name: "作業再開（メンバー席）",
			constantsConfig: repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MemberMaxSeats:           10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Resume,
				ResumeOption: utils.WorkNameOption{
					IsWorkNameSet: false,
				},
			},
			userIsMember: true,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  7,
				UserID:                  "test_user_id",
				WorkName:                "既存作業",
				State:                   repository.BreakState,
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(90 * time.Minute),
			},
			expectedReplyMessage: "@テストユーザー さんが作業を再開します🔥（VIP7番席、自動退室まで90分）",
		},
		{
			name: "作業再開（一般席：作業中）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats: 10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Resume,
				ResumeOption: utils.WorkNameOption{
					IsWorkNameSet: false,
				},
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  5,
				UserID:                  "test_user_id",
				WorkName:                "既存作業",
				State:                   repository.WorkState,
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(90 * time.Minute),
			},
			expectedReplyMessage: "@テストユーザー さん、休憩中のみ使えるコマンドです🙏",
		},
		{
			name: "作業再開（作業名引継ぎ）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats: 10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Resume,
				ResumeOption: utils.WorkNameOption{
					IsWorkNameSet: false, // 作業名未指定
				},
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  5,
				UserID:                  "test_user_id",
				WorkName:                "既存の作業",
				State:                   repository.BreakState,
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(90 * time.Minute),
			},
			expectedReplyMessage: "@テストユーザー さんが作業を再開します🔥（5番席、自動退室まで90分）",
		},
		{
			name: "作業再開（作業名を明示的にクリア）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats: 10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Resume,
				ResumeOption: utils.WorkNameOption{
					IsWorkNameSet: true,
					WorkName:      "", // 空文字列で明示的にクリア
				},
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  5,
				UserID:                  "test_user_id",
				WorkName:                "クリアされる作業",
				State:                   repository.BreakState,
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(90 * time.Minute),
			},
			expectedReplyMessage: "@テストユーザー さんが作業を再開します🔥（5番席、自動退室まで90分）",
		},
		{
			name: "作業再開（作業名を変更）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxSeats: 10,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Resume,
				ResumeOption: utils.WorkNameOption{
					IsWorkNameSet: true,
					WorkName:      "新しい作業",
				},
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:                  5,
				UserID:                  "test_user_id",
				WorkName:                "古い作業",
				State:                   repository.BreakState,
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(90 * time.Minute),
			},
			expectedReplyMessage: "@テストユーザー さんが作業を再開します🔥（5番席、自動退室まで90分）",
		},
	}

	for _, tt := range resumeTestCases {
		t.Run(tt.name, func(t *testing.T) {
			mockDB := mock_repository.NewMockRepository(ctrl)
			mockFirestoreClient := mock_repository.NewMockDBClient(ctrl)
			mockFirestoreClient.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).
				DoAndReturn(
					func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, opts ...firestore.TransactionOption) error {
						tx := &firestore.Transaction{}
						return f(ctx, tx)
					},
				).AnyTimes()
			mockDB.EXPECT().FirestoreClient().Return(mockFirestoreClient).AnyTimes()
			mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").Return(repository.UserDoc{}, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.userIsMember).Return(*tt.currentSeatDoc, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", !tt.userIsMember).Return(repository.SeatDoc{}, status.Errorf(codes.NotFound, "")).AnyTimes()
			mockDB.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), tt.userIsMember).DoAndReturn(func(ctx context.Context, tx *firestore.Transaction, seat repository.SeatDoc, isMemberSeat bool) error {
				assert.Equal(t, tt.currentSeatDoc.SeatID, seat.SeatID)
				assert.Equal(t, tt.currentSeatDoc.UserID, seat.UserID)
				assert.Equal(t, repository.WorkState, seat.State)

				// 作業名の検証
				if tt.commandDetails.ResumeOption.IsWorkNameSet {
					// 明示的に指定された作業名
					assert.Equal(t, tt.commandDetails.ResumeOption.WorkName, seat.WorkName)
				} else {
					// 未指定なら既存の作業名を引き継ぐ
					assert.Equal(t, tt.currentSeatDoc.WorkName, seat.WorkName)
				}
				return nil
			}).MaxTimes(1)
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).MaxTimes(1)

			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), tt.expectedReplyMessage).Return(nil).Times(1)

			app := WorkspaceApp{
				Repository:               mockDB,
				LiveChatBot:              mockLiveChatBot,
				alertOwnerBot:            moderatorbot.DummyMessageBot{},
				ProcessedUserID:          "test_user_id",
				ProcessedUserDisplayName: "テストユーザー",
				Configs: &Configs{
					Constants: tt.constantsConfig,
				},
				nowFunc: func() time.Time { return fixedNow },
			}

			if err := i18n.LoadLocaleFolderFS(); err != nil {
				panic(fmt.Errorf("in LoadLocaleFolderFS(): %w", err))
			}

			// テスト対象の関数を実行
			err := app.Resume(context.Background(), &tt.commandDetails.ResumeOption)

			assert.Nil(t, err)
		})
	}
}

func TestSystem_Order(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	menuDocs := []repository.MenuDoc{
		{
			Code: "black-tea",
			Name: "紅茶",
		},
		{
			Code: "coffee",
			Name: "コーヒー",
		},
	}
	// メニューコードで昇順ソート
	sort.Slice(menuDocs, func(i, j int) bool {
		return menuDocs[i].Code < menuDocs[j].Code
	})

	orderTestCases := []struct {
		name                     string
		constantsConfig          repository.ConstantsConfigDoc
		commandDetails           utils.CommandDetails
		userIsMember             bool
		currentSeatDoc           *repository.SeatDoc
		alreadyOrderedCountToday int64
		newOrderHistory          *repository.OrderHistoryDoc
		expectedReplyMessage     string
	}{
		{
			name: "メニュー注文（一般席）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxDailyOrderCount: 5,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Order,
				OrderOption: utils.OrderOption{
					IntValue:  1,
					ClearFlag: false,
				},
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:   1,
				UserID:   "test_user_id",
				MenuCode: "",
			},
			alreadyOrderedCountToday: 0,
			newOrderHistory: &repository.OrderHistoryDoc{
				UserID:   "test_user_id",
				MenuCode: "black-tea",
			},
			expectedReplyMessage: "@テストユーザー さん、紅茶の注文を受け付けました🍽（本日1回目）",
		},
		{
			name: "メニュー注文（メンバー席）",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxDailyOrderCount: 5,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Order,
				OrderOption: utils.OrderOption{
					IntValue:  1,
					ClearFlag: false,
				},
			},
			userIsMember: true,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:   1,
				UserID:   "test_user_id",
				MenuCode: "",
			},
			alreadyOrderedCountToday: 0,
			newOrderHistory: &repository.OrderHistoryDoc{
				UserID:   "test_user_id",
				MenuCode: "black-tea",
			},
			expectedReplyMessage: "@テストユーザー さん、紅茶の注文を受け付けました🍽（本日1回目）",
		},
		{
			name: "入室してないなら注文できない",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxDailyOrderCount: 5,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Order,
				OrderOption: utils.OrderOption{
					IntValue:  1,
					ClearFlag: false,
				},
			},
			userIsMember:         false,
			currentSeatDoc:       nil,
			expectedReplyMessage: "@テストユーザー さん、入室中のみ使えるコマンドです🚪",
		},
		{
			name: "非メンバーは注文回数に上限あり",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxDailyOrderCount: 5,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Order,
				OrderOption: utils.OrderOption{
					IntValue:  1,
					ClearFlag: false,
				},
			},
			userIsMember: false,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:   1,
				UserID:   "test_user_id",
				MenuCode: "",
			},
			alreadyOrderedCountToday: 5,
			expectedReplyMessage:     "@テストユーザー さん、本日の注文回数が上限（5回）に達しています😔",
		},
		{
			name: "メンバーは注文回数に上限なし",
			constantsConfig: repository.ConstantsConfigDoc{
				MaxDailyOrderCount: 5,
			},
			commandDetails: utils.CommandDetails{
				CommandType: utils.Order,
				OrderOption: utils.OrderOption{
					IntValue:  1,
					ClearFlag: false,
				},
			},
			userIsMember: true,
			currentSeatDoc: &repository.SeatDoc{
				SeatID:   1,
				UserID:   "test_user_id",
				MenuCode: "",
			},
			alreadyOrderedCountToday: 5,
			newOrderHistory: &repository.OrderHistoryDoc{
				UserID:   "test_user_id",
				MenuCode: "black-tea",
			},
			expectedReplyMessage: "@テストユーザー さん、紅茶の注文を受け付けました🍽（本日6回目）",
		},
	}

	for _, tt := range orderTestCases {
		t.Run(tt.name, func(t *testing.T) {
			mockDB := mock_repository.NewMockRepository(ctrl)
			mockFirestoreClient := mock_repository.NewMockDBClient(ctrl)
			mockFirestoreClient.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).
				DoAndReturn(
					func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, opts ...firestore.TransactionOption) error {
						tx := &firestore.Transaction{}
						return f(ctx, tx)
					},
				).AnyTimes()
			mockDB.EXPECT().FirestoreClient().Return(mockFirestoreClient).AnyTimes()
			mockDB.EXPECT().ReadGeneralSeats(gomock.Any()).Return([]repository.SeatDoc{}, nil).AnyTimes()
			mockDB.EXPECT().ReadMemberSeats(gomock.Any()).Return([]repository.SeatDoc{}, nil).AnyTimes()

			if tt.currentSeatDoc != nil {
				mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.userIsMember).Return(*tt.currentSeatDoc, nil).AnyTimes()
			} else {
				mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.userIsMember).Return(repository.SeatDoc{}, status.Errorf(codes.NotFound, "")).AnyTimes()
			}
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", !tt.userIsMember).Return(repository.SeatDoc{}, status.Errorf(codes.NotFound, "")).AnyTimes()

			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			mockDB.EXPECT().ReadAllMenuDocsOrderByCode(gomock.Any()).Return(menuDocs, nil).AnyTimes()
			mockDB.EXPECT().CountUserOrdersOfTheDay(gomock.Any(), "test_user_id", gomock.Any()).Return(tt.alreadyOrderedCountToday, nil).AnyTimes()
			mockDB.EXPECT().CreateOrderHistoryDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			mockDB.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), tt.userIsMember).DoAndReturn(func(ctx context.Context, tx *firestore.Transaction, seat repository.SeatDoc, isMemberSeat bool) error {
				assert.Equal(t, tt.currentSeatDoc.SeatID, seat.SeatID)
				assert.Equal(t, tt.currentSeatDoc.UserID, seat.UserID)
				assert.NotEmpty(t, seat.MenuCode)
				return nil
			}).MaxTimes(1)

			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), tt.expectedReplyMessage).Return(nil).Times(1)

			app := WorkspaceApp{
				Repository:               mockDB,
				LiveChatBot:              mockLiveChatBot,
				alertOwnerBot:            moderatorbot.DummyMessageBot{},
				ProcessedUserID:          "test_user_id",
				ProcessedUserIsMember:    tt.userIsMember,
				ProcessedUserDisplayName: "テストユーザー",
				Configs: &Configs{
					Constants: tt.constantsConfig,
				},
				SortedMenuItems: menuDocs,
			}

			if err := i18n.LoadLocaleFolderFS(); err != nil {
				panic(fmt.Errorf("in LoadLocaleFolderFS(): %w", err))
			}

			// テスト対象の関数を実行
			err := app.Order(context.Background(), &tt.commandDetails.OrderOption)

			assert.Nil(t, err)
		})
	}
}

// 席番号なしで一般席とメンバー席の間を移るときは、新しい入室と同じ選び方で、
// 移動先がすいていれば、だれかの席から番号が2〜4離れた席を選ぶ。
func TestSystem_In_RoomSwitchWithoutSeatID_PrefersNearSeatsWhenTargetRoomIsQuiet(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	// 移動先で10番席だけが使われている。近くの席は 6,7,8,12,13,14。
	nearSeatIDs := []int{6, 7, 8, 12, 13, 14}

	for _, tt := range []struct {
		name            string
		currentIsMember bool
		targetIsMember  bool
	}{
		{name: "一般席からメンバー席へ移る", currentIsMember: false, targetIsMember: true},
		{name: "メンバー席から一般席へ移る", currentIsMember: true, targetIsMember: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			constants := repository.ConstantsConfigDoc{
				YoutubeMembershipEnabled: true,
				MaxSeats:                 30,
				MemberMaxSeats:           30,
				MaxDailyOrderCount:       5,
				DefaultWorkTimeMin:       120,
			}
			currentSeat := repository.SeatDoc{
				SeatID:                  2,
				UserID:                  "test_user_id",
				SessionID:               "session-near-seat",
				UserDisplayName:         "テストユーザー",
				WorkName:                "元の作業",
				State:                   repository.WorkState,
				EnteredAt:               fixedNow.Add(-10 * time.Minute),
				Until:                   fixedNow.Add(50 * time.Minute),
				CurrentStateStartedAt:   fixedNow.Add(-10 * time.Minute),
				CurrentStateUntil:       fixedNow.Add(50 * time.Minute),
				CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
			}

			mockDB := mock_repository.NewMockRepository(ctrl)
			mockDB.EXPECT().FirestoreClient().Return(newSingleAttemptDBClient(ctrl)).AnyTimes()
			mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), gomock.Any()).Return(constants, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.currentIsMember).Return(currentSeat, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", !tt.currentIsMember).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
			targetRoomSeats := []repository.SeatDoc{{SeatID: 10, UserID: "other-user"}}
			if tt.targetIsMember {
				mockDB.EXPECT().ReadMemberSeats(gomock.Any()).Return(targetRoomSeats, nil).Times(1)
			} else {
				mockDB.EXPECT().ReadGeneralSeats(gomock.Any()).Return(targetRoomSeats, nil).Times(1)
			}
			mockDB.EXPECT().ReadSeatLimitsWHITEListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.targetIsMember).Return(nil, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatLimitsBLACKListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), "test_user_id", tt.targetIsMember).Return(nil, nil).AnyTimes()
			mockDB.EXPECT().GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), "test_user_id", gomock.Any(), tt.targetIsMember).Return(nil, nil).AnyTimes()
			mockDB.EXPECT().GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), "test_user_id", gomock.Any(), tt.targetIsMember).Return(nil, nil).AnyTimes()
			mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").Return(repository.UserDoc{
				DefaultStudyMin:    100,
				IsContinuousActive: true,
			}, nil).AnyTimes()
			mockDB.EXPECT().ReadWorkStateSegmentsBySessionID(gomock.Any(), currentSeat.SessionID).Return([]repository.WorkSegmentDoc{}, nil).Times(1)
			mockDB.EXPECT().DeleteSeat(gomock.Any(), gomock.Any(), currentSeat.SeatID, tt.currentIsMember).Return(nil).Times(1)
			mockDB.EXPECT().CreateSeat(gomock.Any(), gomock.Any(), tt.targetIsMember).
				DoAndReturn(func(_ *firestore.Transaction, seat repository.SeatDoc, isMember bool) error {
					assert.Equal(t, tt.targetIsMember, isMember)
					assert.Contains(t, nearSeatIDs, seat.SeatID, "移動先がすいていれば、近くの席を選ぶ")
					return nil
				}).Times(1)
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(2)
			mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
			mockDB.EXPECT().UpdateUserLastExitedDate(gomock.Any(), "test_user_id", fixedNow).Return(nil).Times(1)
			mockDB.EXPECT().UpdateUserTotalTime(gomock.Any(), "test_user_id", gomock.Any(), gomock.Any()).Return(nil).Times(1)
			mockDB.EXPECT().UpdateUserLastEnteredDate(gomock.Any(), "test_user_id", fixedNow).Return(nil).Times(1)

			mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			mockLiveChatBot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).Return(nil).Times(1)

			app := WorkspaceApp{
				Configs:                  &Configs{Constants: constants},
				Repository:               mockDB,
				LiveChatBot:              mockLiveChatBot,
				alertOwnerBot:            moderatorbot.DummyMessageBot{},
				ProcessedUserID:          "test_user_id",
				ProcessedUserDisplayName: "テストユーザー",
				ProcessedUserIsMember:    true,
				nowFunc:                  func() time.Time { return fixedNow },
			}
			inOption := utils.InOption{
				IsMemberSeat:       tt.targetIsMember,
				MinWorkOrderOption: &utils.MinWorkOrderOption{},
			}
			require.NoError(t, app.In(context.Background(), &inOption))
		})
	}
}
