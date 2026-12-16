package main

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
)

func TestSyncDesiredSeats(t *testing.T) {
	current := repository.ConstantsConfigDoc{DesiredMaxSeats: 30, DesiredMemberMaxSeats: 10}

	t.Run("一般席・メンバー席とも同じ値なら書き込まない", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		repo := mock_repository.NewMockRepository(ctrl)
		repo.EXPECT().ReadSystemConstantsConfig(gomock.Any(), nil).Return(current, nil)
		// UpdateDesiredSeats の呼び出しを期待しないため、書き込めば gomock が失敗させる。

		written, err := syncDesiredSeats(context.Background(), repo, SetMaxSeatsParams{DesiredMaxSeats: 30, DesiredMemberMaxSeats: 10})

		require.NoError(t, err)
		assert.False(t, written)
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

			written, err := syncDesiredSeats(context.Background(), repo, tc.params)

			require.NoError(t, err)
			assert.True(t, written)
		})
	}

	t.Run("現在値の読み取りに失敗したら書き込まず、元のエラーを保つ", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		repo := mock_repository.NewMockRepository(ctrl)
		repo.EXPECT().ReadSystemConstantsConfig(gomock.Any(), nil).Return(repository.ConstantsConfigDoc{}, context.DeadlineExceeded)

		written, err := syncDesiredSeats(context.Background(), repo, SetMaxSeatsParams{DesiredMaxSeats: 30, DesiredMemberMaxSeats: 10})

		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.False(t, written)
	})

	t.Run("書き込みに失敗したら元のエラーを保つ", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		repo := mock_repository.NewMockRepository(ctrl)
		errWrite := errors.New("synthetic write failure")
		repo.EXPECT().ReadSystemConstantsConfig(gomock.Any(), nil).Return(current, nil)
		repo.EXPECT().UpdateDesiredSeats(gomock.Any(), nil, 25, 5).Return(errWrite)

		written, err := syncDesiredSeats(context.Background(), repo, SetMaxSeatsParams{DesiredMaxSeats: 25, DesiredMemberMaxSeats: 5})

		require.ErrorIs(t, err, errWrite)
		assert.False(t, written)
	})
}
