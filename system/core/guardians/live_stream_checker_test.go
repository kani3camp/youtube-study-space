package guardians

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
)

// 初期化で読むのは認証設定の1回だけ。メニューや定数など、ほかの読み取りは mock が失敗させる。
func TestNewLiveStreamCheckerReadsOnlyCredentials(t *testing.T) {
	repo := mock_repository.NewMockRepository(gomock.NewController(t))
	repo.EXPECT().ReadCredentialsConfig(gomock.Any(), nil).Return(repository.CredentialsConfigDoc{}, nil).Times(1)

	_, err := NewLiveStreamChecker(t.Context(), repo)

	require.NoError(t, err)
}

func TestNewLiveStreamCheckerKeepsCredentialsError(t *testing.T) {
	errRead := errors.New("synthetic failure")
	repo := mock_repository.NewMockRepository(gomock.NewController(t))
	repo.EXPECT().ReadCredentialsConfig(gomock.Any(), nil).Return(repository.CredentialsConfigDoc{}, errRead)

	_, err := NewLiveStreamChecker(t.Context(), repo)

	require.ErrorIs(t, err, errRead)
}
