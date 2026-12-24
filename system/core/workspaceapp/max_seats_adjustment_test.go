package workspaceapp

import (
	"context"
	"testing"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/seatcapacity"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

// 上限を超える希望席数は反映せず、希望を現在の席数に戻して1回だけ知らせる。もう一方の席の調整は続ける。
// 席数の更新やチャットへの案内など、期待していない呼び出しは gomock が失敗にする。
func TestAdjustMaxSeats_RejectsDesiredSeatsOverLimit(t *testing.T) {
	const over = seatcapacity.MaxSeats + 1
	for _, fixed := range []bool{false, true} {
		ctrl := gomock.NewController(t)
		mockDB := mock_repository.NewMockRepository(ctrl)
		owner := &spyMessageBot{}
		app := WorkspaceApp{Repository: mockDB, LiveChatBot: mock_youtubebot.NewMockLiveChatBot(ctrl), alertOwnerBot: owner}
		stored := repository.ConstantsConfigDoc{
			MaxSeats: 137, DesiredMaxSeats: over,
			MemberMaxSeats: 51, DesiredMemberMaxSeats: over,
			FixedMaxSeatsEnabled: fixed,
		}
		expectTransactions(ctrl, mockDB)
		mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), gomock.Any()).
			DoAndReturn(func(any, any) (repository.ConstantsConfigDoc, error) { return stored, nil }).AnyTimes()
		mockDB.EXPECT().UpdateDesiredMaxSeats(gomock.Any(), gomock.Not(gomock.Nil()), 137).
			Do(func(_, _ any, seats int) { stored.DesiredMaxSeats = seats }).Return(nil).Times(1)
		mockDB.EXPECT().UpdateDesiredMemberMaxSeats(gomock.Any(), gomock.Not(gomock.Nil()), 51).
			Do(func(_, _ any, seats int) { stored.DesiredMemberMaxSeats = seats }).Return(nil).Times(1)

		require.NoError(t, app.AdjustMaxSeats(context.Background()))
		require.Len(t, owner.messages, 2)
		assert.Contains(t, owner.messages[0], "一般席の希望席数（1001）が上限（1000）")
		assert.Contains(t, owner.messages[1], "メンバー席の希望席数（1001）が上限（1000）")

		require.NoError(t, app.AdjustMaxSeats(context.Background()))
		assert.Len(t, owner.messages, 2, "戻した後は知らせない")
	}
}

// 上限ちょうどまでは、これまでどおり席を増やす。
func TestAdjustMaxSeats_AcceptsDesiredSeatsAtLimit(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDB := mock_repository.NewMockRepository(ctrl)
	liveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	owner := &spyMessageBot{}
	app := WorkspaceApp{Repository: mockDB, LiveChatBot: liveChatBot, alertOwnerBot: owner}
	mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), nil).Return(repository.ConstantsConfigDoc{
		MaxSeats: 137, DesiredMaxSeats: seatcapacity.MaxSeats,
		MemberMaxSeats: 51, DesiredMemberMaxSeats: seatcapacity.MaxSeats,
	}, nil)
	liveChatBot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).Return(nil).Times(2)
	mockDB.EXPECT().UpdateMaxSeats(gomock.Any(), nil, seatcapacity.MaxSeats).Return(nil)
	mockDB.EXPECT().UpdateMemberMaxSeats(gomock.Any(), nil, seatcapacity.MaxSeats).Return(nil)

	require.NoError(t, app.AdjustMaxSeats(context.Background()))
	assert.Empty(t, owner.messages)
}

// 上限を超える希望を読んだ後に、モニターの Lambda が上限内の希望を書いたら、戻さずに残し、オーナーにも知らせない。
// 一般席・メンバー席のどちらも、トランザクションの中で読み直した値で判断する。
// 書き込みとチャットへの案内は期待していないので、呼ばれたら gomock が失敗にする。
func TestAdjustMaxSeats_KeepsValidDesiredSeatsWrittenAfterRead(t *testing.T) {
	const over = seatcapacity.MaxSeats + 1
	ctrl := gomock.NewController(t)
	mockDB := mock_repository.NewMockRepository(ctrl)
	owner := &spyMessageBot{}
	app := WorkspaceApp{Repository: mockDB, LiveChatBot: mock_youtubebot.NewMockLiveChatBot(ctrl), alertOwnerBot: owner}
	expectTransactions(ctrl, mockDB)
	mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), nil).Return(repository.ConstantsConfigDoc{
		MaxSeats: 137, DesiredMaxSeats: over,
		MemberMaxSeats: 51, DesiredMemberMaxSeats: over,
	}, nil)
	// 最初の読み取りの後に、Lambda が上限内の希望（一般席 140・メンバー席 60）を書いた。
	mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), gomock.Not(gomock.Nil())).Return(repository.ConstantsConfigDoc{
		MaxSeats: 137, DesiredMaxSeats: 140,
		MemberMaxSeats: 51, DesiredMemberMaxSeats: 60,
	}, nil).Times(2)

	require.NoError(t, app.AdjustMaxSeats(context.Background()))
	assert.Empty(t, owner.messages)
}

// モニターの希望席数で調整する経路は、設定を最初に1回だけ読む。トランザクションは、可変席を減らすときの席数の更新だけに使う。
// 却下したら希望席数を現在の席数に戻す。
// 期待していない読み書きやトランザクションは、gomock が失敗にする。
func TestAdjustMaxSeats_MonitorPathReadsOnceAndUsesTransactionOnlyToShrink(t *testing.T) {
	base := repository.ConstantsConfigDoc{MaxSeats: 15, DesiredMaxSeats: 15, MemberMaxSeats: 6, DesiredMemberMaxSeats: 6, MinVacancyRate: 0.2}
	for _, tc := range []struct {
		name            string
		general, member int
		fixed           bool
		expect          func(db *mock_repository.MockRepositoryMockRecorder)
	}{
		{"増やす", 20, 8, false, func(db *mock_repository.MockRepositoryMockRecorder) {
			db.UpdateMaxSeats(gomock.Any(), nil, 20).Return(nil)
			db.UpdateMemberMaxSeats(gomock.Any(), nil, 8).Return(nil)
		}},
		{"減らす", 10, 4, false, func(db *mock_repository.MockRepositoryMockRecorder) {
			db.ReadGeneralSeats(gomock.Any()).Return(seatsFromFirst(8), nil)
			db.ReadMemberSeats(gomock.Any()).Return(seatsFromFirst(3), nil)
			inTx := gomock.Not(gomock.Nil())
			db.HasSeatAbove(gomock.Any(), inTx, 10, false).Return(false, nil)
			db.UpdateMaxSeats(gomock.Any(), inTx, 10).Return(nil)
			db.HasSeatAbove(gomock.Any(), inTx, 4, true).Return(false, nil)
			db.UpdateMemberMaxSeats(gomock.Any(), inTx, 4).Return(nil)
		}},
		{"固定で減らす", 10, 4, true, func(db *mock_repository.MockRepositoryMockRecorder) {
			db.ReadGeneralSeats(gomock.Any()).Return(seatsFromFirst(10), nil)
			db.ReadMemberSeats(gomock.Any()).Return(seatsFromFirst(4), nil)
			db.UpdateMaxSeats(gomock.Any(), nil, 10).Return(nil)
			db.UpdateMemberMaxSeats(gomock.Any(), nil, 4).Return(nil)
		}},
		{"却下する", 10, 4, false, func(db *mock_repository.MockRepositoryMockRecorder) {
			db.ReadGeneralSeats(gomock.Any()).Return(seatsFromFirst(9), nil)
			db.ReadMemberSeats(gomock.Any()).Return(seatsFromFirst(4), nil)
			db.UpdateDesiredMaxSeats(gomock.Any(), nil, 15).Return(nil)
			db.UpdateDesiredMemberMaxSeats(gomock.Any(), nil, 6).Return(nil)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockDB := mock_repository.NewMockRepository(ctrl)
			liveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			liveChatBot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			constants := base
			constants.DesiredMaxSeats, constants.DesiredMemberMaxSeats, constants.FixedMaxSeatsEnabled = tc.general, tc.member, tc.fixed
			mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), nil).Return(constants, nil).Times(1)
			if tc.name == "減らす" {
				expectTransactions(ctrl, mockDB)
			}
			tc.expect(mockDB.EXPECT())

			app := WorkspaceApp{Repository: mockDB, LiveChatBot: liveChatBot}
			require.NoError(t, app.AdjustMaxSeats(context.Background()))
		})
	}
}

// expectTransactions は、トランザクションの処理をそのまま1回実行する Firestore クライアントを用意する。
func expectTransactions(ctrl *gomock.Controller, mockDB *mock_repository.MockRepository) {
	client := mock_repository.NewMockDBClient(ctrl)
	client.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
			return f(ctx, &firestore.Transaction{})
		},
	).AnyTimes()
	mockDB.EXPECT().FirestoreClient().Return(client).AnyTimes()
}
