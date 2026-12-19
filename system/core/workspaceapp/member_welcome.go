package workspaceapp

import (
	"context"
	"log/slog"
	"time"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/utils"
	"app.modules/internal/logging"
)

const (
	memberWelcomeMaxAge = 24 * time.Hour
	// 予約の有効期限はイベント自体の受付期限より長くし、TTL で削除した後の再取得でも投稿しない。
	memberWelcomeClaimLifetime = 7 * 24 * time.Hour
)

func (app *WorkspaceApp) WelcomeNewMember(ctx context.Context, liveChatID, eventID string, publishedAt time.Time) {
	now := app.currentTime()
	if !app.Configs.Constants.YoutubeMembershipEnabled || liveChatID == "" || eventID == "" ||
		publishedAt.IsZero() || now.Sub(publishedAt) >= memberWelcomeMaxAge {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	claimed, err := app.Repository.ClaimMemberWelcome(ctx, eventID, publishedAt.Add(memberWelcomeClaimLifetime))
	if err != nil {
		slog.WarnContext(ctx, "failed to reserve membership welcome", logging.ErrorClassAttrs("claim_failed", err)...)
		return
	}
	if !claimed {
		return
	}

	// 送信結果が不明でも二重投稿しないように、先に確保した予約は送信結果にかかわらず保持する。
	ctx = withReplyKind(ctx, "新規メンバーへの案内")
	app.sendLiveChatReply(ctx, i18nmsg.MembershipWelcome(utils.MemberInCommand), func(ctx context.Context, message string) error {
		return app.LiveChatBot.PostMessageOnce(ctx, liveChatID, message)
	})
}
