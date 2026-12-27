package workspaceapp

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

type spyMessageBot struct {
	messages          []string
	messagesWithError []string
	errors            []error
}

func (b *spyMessageBot) SendMessage(_ context.Context, message string) error {
	b.messages = append(b.messages, message)
	return nil
}

func (b *spyMessageBot) SendMessageWithError(_ context.Context, message string, err error) error {
	b.messagesWithError = append(b.messagesWithError, message)
	b.errors = append(b.errors, err)
	return nil
}

func TestCheckIfUnwantedWordIncluded_BlocksByChatMessageRegex(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	ctx := context.Background()
	mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	mockLiveChatBot.EXPECT().
		BanUser(gomock.Any(), "test_user_id").
		Return(nil).
		Times(1)

	logBot := &spyMessageBot{}
	alertBot := &spyMessageBot{}
	app := newTestNGWordFilterApp(ctrl, mockLiveChatBot, logBot, alertBot)
	ngWordConfig := NewNGWordConfig(
		[]string{"荒らし"},
		nil,
		nil,
		nil,
	)

	blocked, err := app.CheckIfUnwantedWordIncluded(
		ctx,
		ngWordConfig,
		"test_user_id",
		"これは荒らしです",
		"テストユーザー",
	)
	if err != nil {
		t.Fatalf("CheckIfUnwantedWordIncluded() error = %v", err)
	}
	if !blocked {
		t.Fatal("blocked = false, want true")
	}
	if got, want := len(logBot.messages), 1; got != want {
		t.Fatalf("log messages len = %d, want %d", got, want)
	}
	if !strings.Contains(logBot.messages[0], "禁止ワード: `荒らし`") {
		t.Fatalf("log message does not contain matched regex: %q", logBot.messages[0])
	}
	if got, want := len(alertBot.messages), 0; got != want {
		t.Fatalf("alert messages len = %d, want %d", got, want)
	}
}

func TestCheckIfUnwantedWordIncluded_NotifiesByChatMessageRegex(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	ctx := context.Background()
	mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)

	logBot := &spyMessageBot{}
	alertBot := &spyMessageBot{}
	app := newTestNGWordFilterApp(ctrl, mockLiveChatBot, logBot, alertBot)
	ngWordConfig := NewNGWordConfig(
		nil,
		nil,
		[]string{"要確認"},
		nil,
	)

	blocked, err := app.CheckIfUnwantedWordIncluded(
		ctx,
		ngWordConfig,
		"test_user_id",
		"これは要確認です",
		"テストユーザー",
	)
	if err != nil {
		t.Fatalf("CheckIfUnwantedWordIncluded() error = %v", err)
	}
	if blocked {
		t.Fatal("blocked = true, want false")
	}
	if got, want := len(alertBot.messages), 1; got != want {
		t.Fatalf("alert messages len = %d, want %d", got, want)
	}
	if !strings.Contains(alertBot.messages[0], "禁止ワード: `要確認`") {
		t.Fatalf("alert message does not contain matched regex: %q", alertBot.messages[0])
	}
	if got, want := len(logBot.messages), 0; got != want {
		t.Fatalf("log messages len = %d, want %d", got, want)
	}
}

func TestCheckIfUnwantedWordIncluded_NoMatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	ctx := context.Background()
	mockLiveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)

	logBot := &spyMessageBot{}
	alertBot := &spyMessageBot{}
	app := newTestNGWordFilterApp(ctrl, mockLiveChatBot, logBot, alertBot)
	ngWordConfig := NewNGWordConfig(
		[]string{"荒らし"},
		[]string{"スパム"},
		[]string{"要確認"},
		[]string{"注意"},
	)

	blocked, err := app.CheckIfUnwantedWordIncluded(
		ctx,
		ngWordConfig,
		"test_user_id",
		"通常のメッセージです",
		"テストユーザー",
	)
	if err != nil {
		t.Fatalf("CheckIfUnwantedWordIncluded() error = %v", err)
	}
	if blocked {
		t.Fatal("blocked = true, want false")
	}
	if got, want := len(logBot.messages), 0; got != want {
		t.Fatalf("log messages len = %d, want %d", got, want)
	}
	if got, want := len(alertBot.messages), 0; got != want {
		t.Fatalf("alert messages len = %d, want %d", got, want)
	}
}

// expectNotSeated は、userID の席を調べる読み取りだけを許し、どのルームにも座っていないと答える。
func expectNotSeated(db *mock_repository.MockRepository, userID string) {
	db.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), userID, gomock.Any()).
		Return(repository.SeatDoc{}, errSeatNotFound).AnyTimes()
}

// newTestNGWordFilterApp は、どの席にも座っていない "test_user_id" の発言を確かめる App を返す。
// 席を調べるほかの Firestore の読み書きは、呼ばれると gomock が失敗にする。
func newTestNGWordFilterApp(
	ctrl *gomock.Controller,
	liveChatBot *mock_youtubebot.MockLiveChatBot,
	logBot *spyMessageBot,
	alertBot *spyMessageBot,
) WorkspaceApp {
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	db := mock_repository.NewMockRepository(ctrl)
	db.EXPECT().FirestoreClient().Return(retryingDBClient(ctrl, 1, nil)).AnyTimes()
	expectNotSeated(db, "test_user_id")

	return WorkspaceApp{
		Repository:         db,
		LiveChatBot:        liveChatBot,
		alertModeratorsBot: alertBot,
		logModeratorsBot:   logBot,
		nowFunc:            func() time.Time { return fixedNow },
	}
}

// ブロック対象の NG ワードに一致した発言は、YouTube でのブロックに失敗しても、コマンドとして処理しない。
func TestProcessMessage_BlockedWordIsNotProcessedWhenBanFails(t *testing.T) {
	const (
		userID      = "test_user_id"
		displayName = "テストユーザー"
		message     = "!in work 荒らしの作業"
	)
	tests := []struct {
		name   string
		config NGWordConfig
	}{
		{name: "chat_message", config: NewNGWordConfig([]string{"荒らし"}, nil, nil, nil)},
		{name: "channel_name", config: NewNGWordConfig(nil, []string{"テスト"}, nil, nil)},
		// 手前に使えない正規表現があっても、後ろの NG ワードを確認する。
		{name: "chat_message_after_invalid_regex", config: NewNGWordConfig([]string{"(", "荒らし"}, nil, nil, nil)},
		{name: "channel_name_after_invalid_regex", config: NewNGWordConfig([]string{"("}, []string{"(", "テスト"}, nil, nil)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			// 返信は許可しない（呼ばれると gomock が失敗にする）。Firestore は newTestNGWordFilterApp を参照。
			liveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			liveChatBot.EXPECT().BanUser(gomock.Any(), userID).Return(errors.New("ban failed"))
			owner := &spyMessageBot{}
			moderatorLog := &spyMessageBot{}
			app := newTestNGWordFilterApp(ctrl, liveChatBot, moderatorLog, &spyMessageBot{})
			app.Configs = &Configs{LiveChatBotChannelID: testBotChannelID}
			app.alertOwnerBot = owner

			err := app.ProcessMessage(context.Background(), tt.config, message, userID, displayName, "", false, false, false)

			require.NoError(t, err)
			require.Len(t, owner.errors, 1)
			notice := owner.errors[0].Error()
			assert.Contains(t, notice, userID, "手でブロックできるよう、対象を知らせる")
			assert.Contains(t, notice, "ブロックできませんでした")
			assert.NotContains(t, notice, displayName)
			assert.NotContains(t, notice, "荒らし")
			assert.Empty(t, moderatorLog.messages, "ブロックしたという記録は残さない")
		})
	}
}

// ブロックに失敗したときは、どのコマンドの発言も実行しない（入室以外も）。席を調べるほかの Firestore の読み書きと返信は、呼ばれると gomock が失敗にする。
func TestProcessMessage_BlockedWordIsNotProcessedForAnyCommandWhenBanFails(t *testing.T) {
	const userID = "test_user_id"
	for _, message := range []string{
		"!out 荒らし",
		"!change work 荒らし",
		"!more 30 荒らし",
		"!report 荒らし",
		"!my min 30 荒らし",
		"/in work 荒らし",
		"!kick 1 荒らし",
		"!block 1 荒らし",
	} {
		t.Run(message, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			liveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			liveChatBot.EXPECT().BanUser(gomock.Any(), userID).Return(errors.New("ban failed"))
			app := newTestNGWordFilterApp(ctrl, liveChatBot, &spyMessageBot{}, &spyMessageBot{})
			app.Configs = &Configs{LiveChatBotChannelID: testBotChannelID}
			app.alertOwnerBot = &spyMessageBot{}
			config := NewNGWordConfig([]string{"荒らし"}, nil, nil, nil)

			// モデレーターとオーナーの発言は NG ワードの対象外なので、一般の利用者として送る。
			err := app.ProcessMessage(context.Background(), config, message, userID, "テストユーザー", "", false, false, false)

			require.NoError(t, err)
		})
	}
}

// 使えない正規表現があっても、残りの NG ワードをすべて確認し、エラーも返す。
func TestCheckUnwantedWords_InvalidRegexDoesNotStopOtherChecks(t *testing.T) {
	const invalid = "("
	tests := []struct {
		name   string
		config NGWordConfig
		want   unwantedWordCheck
	}{
		{name: "block_chat", config: NewNGWordConfig([]string{invalid, "荒らし"}, nil, nil, nil), want: unwantedWordBlocked},
		{name: "block_channel", config: NewNGWordConfig([]string{invalid}, []string{invalid, "テスト"}, nil, nil), want: unwantedWordBlocked},
		{name: "notify_chat", config: NewNGWordConfig([]string{invalid}, []string{invalid}, []string{invalid, "荒らし"}, nil), want: unwantedWordNotified},
		{name: "notify_channel", config: NewNGWordConfig([]string{invalid}, []string{invalid}, []string{invalid}, []string{invalid, "テスト"}), want: unwantedWordNotified},
		{name: "no_match", config: NewNGWordConfig([]string{invalid}, []string{invalid}, []string{invalid}, []string{invalid}), want: unwantedWordNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			liveChatBot := mock_youtubebot.NewMockLiveChatBot(ctrl)
			if tt.want == unwantedWordBlocked {
				liveChatBot.EXPECT().BanUser(gomock.Any(), "test_user_id").Return(nil)
			}
			app := newTestNGWordFilterApp(ctrl, liveChatBot, &spyMessageBot{}, &spyMessageBot{})

			got, err := app.checkUnwantedWords(context.Background(), tt.config, "test_user_id", "これは荒らしです", "テストユーザー")

			assert.Equal(t, tt.want, got)
			require.Error(t, err)
		})
	}
}

// stalledDBClient は、応答が止まった Firestore。ctx が終わるまで戻らない。
type stalledDBClient struct{ repository.DBClient }

func (stalledDBClient) RunTransaction(ctx context.Context, _ func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
	<-ctx.Done()
	return ctx.Err() //nolint:wrapcheck // 本番と同じエラーを返す。
}

// Firestore の応答が止まっていても、席から外すのを期限で諦め、ブロックして記録し、次の発言の処理へ進む。
func TestProcessMessage_BlocksEvenIfSeatExitStalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newEntryTimeHarness(t, nil)
		h.repo.db = stalledDBClient{}
		h.ngWords = NewNGWordConfig([]string{"禁止語"}, nil, nil, nil)
		start := time.Now()

		h.say(t, viewerA, "禁止語の発言")

		assert.Equal(t, blockedUserExitTimeout, time.Since(start))
		assert.Equal(t, []string{viewerA.id}, h.banned)
		assert.Empty(t, h.posts)
		require.Len(t, h.toMods.messages, 1)
		require.Len(t, h.toOwner.errors, 1)
		require.ErrorIs(t, h.toOwner.errors[0], context.DeadlineExceeded)
	})
}
