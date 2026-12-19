package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/api/option"
	"google.golang.org/api/youtube/v3"

	"app.modules/core/i18n"
	"app.modules/core/repository"
	mockrepository "app.modules/core/repository/mocks"
	"app.modules/core/workspaceapp"
	"app.modules/core/youtubebot"
)

func TestPollWelcomesNewMembersOnce(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	const chatID = "test-chat"
	publishedAt := time.Now().UTC().Truncate(time.Second)
	newEvent := func(id, eventType string) *youtube.LiveChatMessage {
		return &youtube.LiveChatMessage{
			Id: id,
			Snippet: &youtube.LiveChatMessageSnippet{
				Type:        eventType,
				PublishedAt: publishedAt.Format(time.RFC3339),
			},
		}
	}
	join := newEvent("join", youtubebot.NewSponsorEvent)
	join.Snippet.NewSponsorDetails = &youtube.LiveChatNewSponsorDetails{}
	historyJoin := newEvent("history-join", youtubebot.NewSponsorEvent)
	historyJoin.Snippet.NewSponsorDetails = &youtube.LiveChatNewSponsorDetails{}
	upgrade := newEvent("upgrade", youtubebot.NewSponsorEvent)
	upgrade.Snippet.NewSponsorDetails = &youtube.LiveChatNewSponsorDetails{IsUpgrade: true}
	oldJoin := newEvent("old-join", youtubebot.NewSponsorEvent)
	oldJoin.Snippet.NewSponsorDetails = &youtube.LiveChatNewSponsorDetails{}
	oldJoin.Snippet.PublishedAt = publishedAt.Add(-25 * time.Hour).Format(time.RFC3339)

	pages := map[string]youtube.LiveChatMessageListResponse{
		"": {NextPageToken: "saved", Items: []*youtube.LiveChatMessage{historyJoin}},
		"saved": {
			NextPageToken: "after",
			Items: []*youtube.LiveChatMessage{
				join, upgrade, oldJoin,
				newEvent("missing-details", youtubebot.NewSponsorEvent),
				newEvent("milestone", youtubebot.MemberMilestoneChatEvent),
				newEvent("gift-purchase", youtubebot.MembershipGiftingEvent),
				newEvent("gift-received", "giftMembershipReceivedEvent"),
			},
		},
		"after": {NextPageToken: "done"},
	}
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/youtube/v3/liveChat/messages", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			page, ok := pages[r.URL.Query().Get("pageToken")]
			assert.True(t, ok)
			assert.NoError(t, json.NewEncoder(w).Encode(page))
		case http.MethodPost:
			var message youtube.LiveChatMessage
			if assert.NoError(t, json.NewDecoder(r.Body).Decode(&message)) && assert.NotNil(t, message.Snippet) {
				assert.Equal(t, chatID, message.Snippet.LiveChatId)
				if assert.NotNil(t, message.Snippet.TextMessageDetails) {
					assert.Equal(t, "メンバーになってくれてありがとうございます！\nチャットに「/in」と入力すると、メンバー限定ルームの空いている席に座れます。", message.Snippet.TextMessageDetails.MessageText)
				}
			}
			posts.Add(1)
			_, err := fmt.Fprint(w, "{}")
			assert.NoError(t, err)
		default:
			t.Errorf("unexpected request: %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(server.Close)

	ctx := t.Context()
	service, err := youtube.NewService(ctx, option.WithEndpoint(server.URL+"/"), option.WithHTTPClient(server.Client()), option.WithoutAuthentication())
	require.NoError(t, err)
	store := mockrepository.NewMockRepository(gomock.NewController(t))
	saved := repository.LiveChatPosition{LiveChatID: chatID, PageToken: "saved"}
	after := repository.LiveChatPosition{LiveChatID: chatID, PageToken: "after"}
	done := repository.LiveChatPosition{LiveChatID: chatID, PageToken: "done"}
	gomock.InOrder(
		store.EXPECT().UpdateLiveChatPosition(ctx, saved).Return(nil),
		store.EXPECT().UpdateLiveChatPosition(ctx, after).Return(nil),
		store.EXPECT().ReadLiveChatPosition(ctx).Return(after, nil),
		store.EXPECT().UpdateLiveChatPosition(ctx, done).Return(nil),
	)
	newApp := func() *workspaceapp.WorkspaceApp {
		app := &workspaceapp.WorkspaceApp{
			Configs:     &workspaceapp.Configs{Constants: repository.ConstantsConfigDoc{YoutubeMembershipEnabled: true}},
			Repository:  store,
			LiveChatBot: &youtubebot.YoutubeLiveChatBot{BotYoutubeService: service},
		}
		app.LogOwnerMessages()
		return app
	}

	app := newApp()
	var ngWords workspaceapp.NGWordConfig
	history, err := pollOnce(ctx, app, ngWords, false, repository.LiveChatPosition{LiveChatID: chatID})
	require.NoError(t, err)
	assert.Zero(t, posts.Load())

	_, err = pollOnce(ctx, app, ngWords, false, history.Next)
	require.NoError(t, err)
	assert.Equal(t, int32(1), posts.Load())

	// 再起動した Bot は保存済みの取得位置から再開する。
	restarted := newApp()
	position, err := restarted.GetLiveChatPosition(ctx)
	require.NoError(t, err)
	_, err = pollOnce(ctx, restarted, ngWords, false, position)
	require.NoError(t, err)
	assert.Equal(t, int32(1), posts.Load())
}
