package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/seatcapacity"
)

func TestSyncDesiredSeats(t *testing.T) {
	current := repository.ConstantsConfigDoc{DesiredMaxSeats: 30, DesiredMemberMaxSeats: 10}

	t.Run("一般席・メンバー席とも同じ値なら書き込まない", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		repo := mock_repository.NewMockRepository(ctrl)
		repo.EXPECT().ReadSystemConstantsConfig(gomock.Any(), nil).Return(current, nil)
		// UpdateDesiredSeats の呼び出しを期待しないため、書き込めば gomock が失敗させる。

		err := syncDesiredSeats(context.Background(), repo, SetMaxSeatsParams{DesiredMaxSeats: 30, DesiredMemberMaxSeats: 10})

		require.NoError(t, err)
	})

	for _, tc := range []struct {
		name   string
		params SetMaxSeatsParams
	}{
		{name: "一般席だけ異なる", params: SetMaxSeatsParams{DesiredMaxSeats: 31, DesiredMemberMaxSeats: 10}},
		{name: "メンバー席だけ異なる", params: SetMaxSeatsParams{DesiredMaxSeats: 30, DesiredMemberMaxSeats: 11}},
		{name: "両方異なる", params: SetMaxSeatsParams{DesiredMaxSeats: 25, DesiredMemberMaxSeats: 5}},
	} {
		t.Run(tc.name+"なら2項目を1回の更新で書く", func(t *testing.T) {
			ctrl := gomock.NewController(t)
			repo := mock_repository.NewMockRepository(ctrl)
			repo.EXPECT().ReadSystemConstantsConfig(gomock.Any(), nil).Return(current, nil)
			repo.EXPECT().UpdateDesiredSeats(gomock.Any(), nil, tc.params.DesiredMaxSeats, tc.params.DesiredMemberMaxSeats).Return(nil).Times(1)

			err := syncDesiredSeats(context.Background(), repo, tc.params)

			require.NoError(t, err)
		})
	}

	t.Run("現在値の読み取りに失敗したら書き込まず、元のエラーを保つ", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		repo := mock_repository.NewMockRepository(ctrl)
		repo.EXPECT().ReadSystemConstantsConfig(gomock.Any(), nil).Return(repository.ConstantsConfigDoc{}, context.DeadlineExceeded)

		err := syncDesiredSeats(context.Background(), repo, SetMaxSeatsParams{DesiredMaxSeats: 30, DesiredMemberMaxSeats: 10})

		require.ErrorIs(t, err, context.DeadlineExceeded)
	})

	t.Run("書き込みに失敗したら元のエラーを保つ", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		repo := mock_repository.NewMockRepository(ctrl)
		errWrite := errors.New("synthetic write failure")
		repo.EXPECT().ReadSystemConstantsConfig(gomock.Any(), nil).Return(current, nil)
		repo.EXPECT().UpdateDesiredSeats(gomock.Any(), nil, 25, 5).Return(errWrite)

		err := syncDesiredSeats(context.Background(), repo, SetMaxSeatsParams{DesiredMaxSeats: 25, DesiredMemberMaxSeats: 5})

		require.ErrorIs(t, err, errWrite)
	})
}

// 上限を超える希望席数は、Firestore などへ接続する前に断る。
func TestSetDesiredMaxSeats_RejectsSeatsOverLimit(t *testing.T) {
	// 断られずに先へ進んだときも、実際の環境へ接続せずに失敗させる。
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	over := seatcapacity.MaxSeats + 1
	for _, params := range []SetMaxSeatsParams{
		{DesiredMaxSeats: over, DesiredMemberMaxSeats: 51},
		{DesiredMaxSeats: 137, DesiredMemberMaxSeats: over},
		{DesiredMaxSeats: over},
	} {
		body, err := json.Marshal(params)
		require.NoError(t, err)

		response, err := SetDesiredMaxSeats(context.Background(), events.APIGatewayProxyRequest{Body: string(body)})

		require.NoError(t, err)
		require.Equal(t, http.StatusBadRequest, response.StatusCode)
		require.JSONEq(t, `{"result":"error","message":"desired seats exceed the limit"}`, response.Body)
	}
}
