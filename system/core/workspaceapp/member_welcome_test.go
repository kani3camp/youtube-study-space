package workspaceapp

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"app.modules/core/i18n"
	mockmoderatorbot "app.modules/core/moderatorbot/mocks"
	"app.modules/core/repository"
	mockyoutubebot "app.modules/core/youtubebot/mocks"
)

func TestWelcomeNewMemberSkipsWhenMembershipIsDisabled(t *testing.T) {
	// チャットへの投稿が1回でも発生すると、予期しない呼び出しとして失敗する。
	app := &WorkspaceApp{
		Configs:     &Configs{Constants: repository.ConstantsConfigDoc{YoutubeMembershipEnabled: false}},
		LiveChatBot: mockyoutubebot.NewMockLiveChatBot(gomock.NewController(t)),
	}

	app.WelcomeNewMember(t.Context(), "test-chat", time.Now())
}

func TestWelcomeNewMemberNotifiesOwnerAfterPostDeadline(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	synctest.Test(t, func(t *testing.T) {
		ctrl := gomock.NewController(t)
		liveChat := mockyoutubebot.NewMockLiveChatBot(ctrl)
		owner := mockmoderatorbot.NewMockMessageBot(ctrl)
		app := &WorkspaceApp{
			Configs:       &Configs{Constants: repository.ConstantsConfigDoc{YoutubeMembershipEnabled: true}},
			LiveChatBot:   liveChat,
			alertOwnerBot: owner,
		}
		const liveChatID = "test-chat"
		liveChat.EXPECT().PostMessageOnce(gomock.Any(), liveChatID, gomock.Any()).
			DoAndReturn(func(ctx context.Context, _, _ string) error {
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				assert.Equal(t, time.Now().Add(30*time.Second), deadline)
				<-ctx.Done()
				require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
				return ctx.Err()
			})
		owner.EXPECT().SendMessage(gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, message string) error {
				assert.NoError(t, ctx.Err())
				assert.Contains(t, message, "返信を送れませんでした")
				assert.Contains(t, message, "新規メンバーへの案内")
				assert.Contains(t, message, "kind=timeout")
				return ctx.Err()
			})

		app.WelcomeNewMember(t.Context(), liveChatID, time.Now())
	})
}
