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
