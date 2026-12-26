package workspaceapp

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	i18nmsg "app.modules/core/i18n/typed"
	mock_moderatorbot "app.modules/core/moderatorbot/mocks"
	"app.modules/core/repository"
)

// 受け付けられない入力には、直し方を1回だけ返信する。
// ハーネスの Repository は利用者の登録の確認だけを許すため、席や記録を読み書きすると失敗する。
func TestProcessMessage_InvalidInputRepliesWithoutTouchingSeats(t *testing.T) {
	for _, tc := range []struct{ message, want string }{
		{"!in min 9", "作業時間（分）は10〜360の値にしてください⏱️"},
		{"!in min 361", "作業時間（分）は10〜360の値にしてください⏱️"},
		{"!in order 3", "メニュー番号は1〜2の値にしてください📋"},
		{"!-1", "席番号は0以上の値にしてください🪑"},
		{"!order 0", "メニュー番号は1〜2の値にしてください📋"},
		{"!order 3", "メニュー番号は1〜2の値にしてください📋"},
		{"!more 0", "延長時間（分）は1以上の値にしてください⏱️"},
		{"!break 4", "休憩時間（分）は5〜60の値にしてください⏰"},
		{"!break 61", "休憩時間（分）は5〜60の値にしてください⏰"},
		{"!my min 9", "作業時間（分）は10〜360の値にしてください⏱️"},
		{"!kick 0", "席番号は1以上の値にしてください🪑"},
		{"!check 0", "席番号は1以上の値にしてください🪑"},
		{"!block 0", "席番号は1以上にしてください。"},
		{"!kick", "席番号を指定してください🪑"},
		{"!report", "!reportのあとにスペースを空けてメッセージを書いてください📝"},
	} {
		t.Run(tc.message, func(t *testing.T) {
			h := newMissingPrefixHintHarness(t)
			h.app.Configs.Constants.MinBreakDurationMin = 5
			h.app.Configs.Constants.MaxBreakDurationMin = 60
			h.app.SortedMenuItems = []repository.MenuDoc{{Code: "black-tea", Name: "紅茶"}, {Code: "coffee", Name: "コーヒー"}}

			h.send(t, "viewer", tc.message)

			assert.Equal(t, []string{"@テストユーザー さん、" + tc.want}, h.posts)
		})
	}
}

// !report は全文をオーナーとモデレーターへ届ける。チャンネル ID はオーナーにだけ伝える。
// どちらか一方に届けば、通報した人への返信は変わらない。だれにも届かなかったときだけ、送れなかったと返す。
// モデレーターへ届かなかったときは、オーナーにも失敗を知らせる。
func TestProcessMessage_Report(t *testing.T) {
	const (
		ownerReport     = "【!report受信】\nチャンネルID: reporter-id\nチャンネル名: テストユーザー\n\n!report 3番席の 作業名が不適切です"
		moderatorReport = "【!report受信】\nチャンネル名: `テストユーザー`\nメッセージ: `!report 3番席の 作業名が不適切です`"
		delivered       = "@テストユーザー さん、管理者へメッセージを送信しました⚠"
		undelivered     = "@テストユーザー さん、メッセージを送信できませんでした🙏 時間をおいてもう一度お試しください"
	)
	deliverErr := errors.New("synthetic delivery failure")
	for _, tc := range []struct {
		name                    string
		ownerErr, moderatorsErr error
		wantReply               string
	}{
		{name: "両方に届く", wantReply: delivered},
		{name: "モデレーターへ届かない", moderatorsErr: deliverErr, wantReply: delivered},
		{name: "オーナーへ届かない", ownerErr: deliverErr, wantReply: delivered},
		{name: "だれにも届かない", ownerErr: deliverErr, moderatorsErr: deliverErr, wantReply: undelivered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newMissingPrefixHintHarness(t)
			ctrl := gomock.NewController(t)
			owner, moderators := mock_moderatorbot.NewMockMessageBot(ctrl), mock_moderatorbot.NewMockMessageBot(ctrl)
			var ownerMessages []string
			owner.EXPECT().SendMessage(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, message string) error {
				ownerMessages = append(ownerMessages, message)
				return tc.ownerErr
			}).AnyTimes()
			moderators.EXPECT().SendMessage(gomock.Any(), moderatorReport).Return(tc.moderatorsErr).Times(1)
			h.app.alertOwnerBot, h.app.alertModeratorsBot = owner, moderators

			h.send(t, "reporter-id", "!report 3番席の 作業名が不適切です")

			assert.Equal(t, []string{tc.wantReply}, h.posts)
			require.NotEmpty(t, ownerMessages)
			assert.Equal(t, ownerReport, ownerMessages[0])
			if tc.moderatorsErr == nil {
				assert.Len(t, ownerMessages, 1)
				return
			}
			require.Len(t, ownerMessages, 2, "モデレーターへの失敗は、オーナーへ1回だけ知らせる")
			assert.Contains(t, ownerMessages[1], "直前の通報をモデレーターへ送れませんでした")
		})
	}
}

// 投稿から時間がたってから処理する発言では、席番号で相手を指す !kick と !block を実行せず、もう一度送るよう返信する。
// ハーネスの Repository は席を読むと失敗するため、席にいる人を読んだ（処分した）ことも検出できる。
func TestProcessMessage_DelayedMessageDoesNotRunSeatTargetedCommands(t *testing.T) {
	for _, tc := range []struct{ message, command string }{
		{"!kick 12", "!kick"},
		{"!block 12", "!block"},
		{"/kick 12", "/kick"},
		{"/block 12", "/block"},
	} {
		t.Run(tc.message, func(t *testing.T) {
			h := newMissingPrefixHintHarness(t)

			err := h.app.ProcessMessage(WithDelayedMessage(h.ctx), NGWordConfig{}, tc.message, "moderator", "テストユーザー", "", true, false, true)

			require.NoError(t, err)
			assert.Equal(t, []string{i18nmsg.CommandDelayedTarget("テストユーザー", tc.command)}, h.posts)
		})
	}
}

// 権限のない人が遅れて処理する !kick・!block を送ったときは、遅れの案内ではなく、今までどおりの権限エラーを返す。
func TestProcessMessage_DelayedSeatTargetedCommandByNonModeratorRepliesPermissionError(t *testing.T) {
	for _, tc := range []struct{ message, command string }{
		{"!kick 12", "!kick"},
		{"!block 12", "!block"},
	} {
		t.Run(tc.message, func(t *testing.T) {
			h := newMissingPrefixHintHarness(t)

			err := h.app.ProcessMessage(WithDelayedMessage(h.ctx), NGWordConfig{}, tc.message, "viewer", "テストユーザー", "", false, false, false)

			require.NoError(t, err)
			assert.Equal(t, []string{i18nmsg.CommandPermission("テストユーザー", tc.command)}, h.posts)
		})
	}
}
