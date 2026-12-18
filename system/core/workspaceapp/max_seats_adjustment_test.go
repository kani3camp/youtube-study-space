package workspaceapp

import (
	"context"
	"testing"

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
		mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), nil).
			DoAndReturn(func(any, any) (repository.ConstantsConfigDoc, error) { return stored, nil }).Times(2)
		mockDB.EXPECT().UpdateDesiredMaxSeats(gomock.Any(), nil, 137).
			Do(func(_, _ any, seats int) { stored.DesiredMaxSeats = seats }).Return(nil).Times(1)
		mockDB.EXPECT().UpdateDesiredMemberMaxSeats(gomock.Any(), nil, 51).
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
