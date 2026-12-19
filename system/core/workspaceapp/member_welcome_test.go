package workspaceapp

import (
	"testing"
	"time"

	"go.uber.org/mock/gomock"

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
