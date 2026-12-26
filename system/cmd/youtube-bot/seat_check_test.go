package main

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
	"app.modules/core/seatcapacity"
	"app.modules/core/workspaceapp"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

// 環境変数が未設定なら、設定だけを読み、モニターが書いた希望席数で調整する。
// 利用人数の集計（ReadSeatControlSnapshot）や希望席数の書き込みは期待していないので、呼ばれたら gomock が失敗にする。
func TestNewSeatCheck_DefaultUsesMonitorRequest(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDB := mock_repository.NewMockRepository(ctrl)
	liveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), nil).Return(repository.ConstantsConfigDoc{
		MaxSeats: 10, DesiredMaxSeats: 13, MemberMaxSeats: 4, DesiredMemberMaxSeats: 4,
	}, nil).Times(2)
	liveChatBot.EXPECT().PostMessage(gomock.Any(), "席を増やします↗").Return(nil)
	mockDB.EXPECT().UpdateMaxSeats(gomock.Any(), nil, 13).Return(nil)

	check := newSeatCheck(&workspaceapp.WorkspaceApp{Repository: mockDB, LiveChatBot: liveChatBot}, func(string) string { return "" })
	check(context.Background())
}

// 環境変数で部屋構成を指定すると、希望席数を自分で計算するための値を読む。一致していれば何も書かない。
func TestNewSeatCheck_EnabledByRoomConfigEnv(t *testing.T) {
	rooms, err := seatcapacity.LoadRoomConfig("DEV")
	require.NoError(t, err)
	basicSeats := rooms.General.BasicSeats

	ctrl := gomock.NewController(t)
	mockDB := mock_repository.NewMockRepository(ctrl)
	mockDB.EXPECT().ReadSeatControlSnapshot(gomock.Any()).Return(repository.SeatControlSnapshot{SeatControlSettings: repository.SeatControlSettings{
		MaxSeats: basicSeats, DesiredMaxSeats: basicSeats, FixedMaxSeatsEnabled: true,
	}}, nil)

	check := newSeatCheck(&workspaceapp.WorkspaceApp{Repository: mockDB}, func(name string) string {
		if name == workspaceapp.SeatControlRoomConfigEnv {
			return "DEV"
		}
		return ""
	})
	check(context.Background())
}

// 席数の設定の読み取りが応答しなくても、期限で打ち切ってチャットの処理へ戻る。
// オーナーへの通知先は用意していないので、期限切れを確認のたびに知らせると panic で失敗する。
func TestCheckDesiredMaxSeatsGivesUpWhenReadHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mockDB := mock_repository.NewMockRepository(gomock.NewController(t))
		mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), nil).DoAndReturn(
			func(ctx context.Context, _ *firestore.Transaction) (repository.ConstantsConfigDoc, error) {
				select {
				case <-ctx.Done():
				case <-time.After(time.Hour):
				}
				return repository.ConstantsConfigDoc{}, ctx.Err()
			})

		start := time.Now()
		checkDesiredMaxSeats(t.Context(), &workspaceapp.WorkspaceApp{Repository: mockDB})

		assert.Equal(t, 20*time.Second, time.Since(start))
	})
}
