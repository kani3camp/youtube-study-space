package workspaceapp

import (
	"context"
	"time"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/utils"
)

const memberWelcomeMaxAge = 24 * time.Hour

func (app *WorkspaceApp) WelcomeNewMember(ctx context.Context, liveChatID string, publishedAt time.Time) {
	if !app.Configs.Constants.YoutubeMembershipEnabled || liveChatID == "" ||
		publishedAt.IsZero() || app.currentTime().Sub(publishedAt) >= memberWelcomeMaxAge {
		return
	}

	ctx = withReplyKind(ctx, "新規メンバーへの案内")
	app.sendLiveChatReply(ctx, i18nmsg.MembershipWelcome(utils.MemberInCommand), func(ctx context.Context, message string) error {
		postCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return app.LiveChatBot.PostMessageOnce(postCtx, liveChatID, message)
	})
}
