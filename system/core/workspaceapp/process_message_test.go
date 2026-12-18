package workspaceapp

import (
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
// モデレーターへ届かなくても、通報した人への返信は変わらず、オーナーが失敗に気づける。
func TestProcessMessage_Report(t *testing.T) {
	for _, tc := range []struct {
		name       string
		deliverErr error
	}{
		{name: "モデレーターへ届く"},
		{name: "モデレーターへ届かない", deliverErr: errors.New("synthetic delivery failure")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newMissingPrefixHintHarness(t)
			owner := &spyMessageBot{}
			moderators := mock_moderatorbot.NewMockMessageBot(gomock.NewController(t))
			moderators.EXPECT().SendMessage(gomock.Any(), "【!report受信】\nチャンネル名: `テストユーザー`\nメッセージ: `!report 3番席の 作業名が不適切です`").Return(tc.deliverErr).Times(1)
			h.app.alertOwnerBot, h.app.alertModeratorsBot = owner, moderators

			h.send(t, "reporter-id", "!report 3番席の 作業名が不適切です")

			require.NotEmpty(t, owner.messages)
			assert.Equal(t, "【!report受信】\nチャンネルID: reporter-id\nチャンネル名: テストユーザー\n\n!report 3番席の 作業名が不適切です", owner.messages[0])
			assert.Equal(t, []string{"@テストユーザー さん、管理者へメッセージを送信しました⚠"}, h.posts)
			failureNotices := len(owner.messages) - 1 + len(owner.messagesWithError)
			assert.Equal(t, tc.deliverErr != nil, failureNotices == 1, "失敗したときだけ、オーナーへ1回知らせる")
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
