package youtubebot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/api/googleapi"

	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
)

const (
	endedChatID  = "ended-chat"
	activeChatID = "active-chat"
)

// apiReply は、偽の YouTube がチャットの取得に返す答え。reason があればエラー、なければ2件の発言。
type apiReply struct {
	status int
	reason string
}

var (
	twoMessages      = apiReply{status: http.StatusOK}
	chatEnded        = apiReply{http.StatusForbidden, "liveChatEnded"}
	pageTokenInvalid = apiReply{http.StatusBadRequest, "pageTokenInvalid"}
)

// newSwitchTestBot は、チャットの取得には "チャットID/取得位置" ごとの replies を順に返し、配信の一覧には activeChatIDs を返す Bot を作る。
// 2つ目の戻り値に、取得の要求を届いた順に記録する。
func newSwitchTestBot(t *testing.T, replies map[string][]apiReply, activeChatIDs ...string) (*YoutubeLiveChatBot, *[]string, *mock_repository.MockRepository) {
	t.Helper()
	requests := &[]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/youtube/v3/liveBroadcasts":
			var items []string
			for _, id := range activeChatIDs {
				items = append(items, `{"snippet":{"liveChatId":"`+id+`"}}`)
			}
			w.Header().Set("Content-Type", "application/json")
			writeResponseBody(t, w, `{"items":[%s]}`, strings.Join(items, ","))
		case r.Method == http.MethodPost:
			writeGoogleAPIError(t, w, http.StatusInternalServerError, "backendError")
		default:
			key := r.URL.Query().Get("liveChatId") + "/" + r.URL.Query().Get("pageToken")
			*requests = append(*requests, key)
			if len(replies[key]) == 0 {
				t.Errorf("unexpected request: %s", key)
				writeGoogleAPIError(t, w, http.StatusInternalServerError, "unexpected")
				return
			}
			reply := replies[key][0]
			replies[key] = replies[key][1:]
			if reply.reason != "" {
				writeGoogleAPIError(t, w, reply.status, reply.reason)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			writeResponseBody(t, w, `{"items":[{"id":"1"},{"id":"2"}],"nextPageToken":"next","pollingIntervalMillis":1000}`)
		}
	}))
	t.Cleanup(server.Close)

	store := mock_repository.NewMockRepository(gomock.NewController(t))
	service := newTestYouTubeService(t, server)
	return &YoutubeLiveChatBot{
		LiveChatID:            endedChatID,
		ChannelYoutubeService: service,
		BotYoutubeService:     service,
		FirestoreController:   store,
	}, requests, store
}

// 受信側が先に配信の切り替わりに気づいたら、古い取得位置を新しいチャットへ送らず、切り替え前後の古い発言も返さない。
func TestListMessagesDropsPageTokenAndHistoryWhenStreamSwitched(t *testing.T) {
	bot, requests, store := newSwitchTestBot(t, map[string][]apiReply{
		endedChatID + "/old":   {chatEnded},
		activeChatID + "/":     {twoMessages},
		activeChatID + "/next": {twoMessages},
	}, activeChatID)
	store.EXPECT().SwitchLiveChat(gomock.Any(), activeChatID).Return(nil)

	page, err := bot.ListMessages(t.Context(), repository.LiveChatPosition{LiveChatID: endedChatID, PageToken: "old"})

	require.NoError(t, err)
	assert.Empty(t, page.Messages)
	assert.Equal(t, 2, page.SkippedMessages)
	assert.Equal(t, repository.LiveChatPosition{LiveChatID: activeChatID, PageToken: "next"}, page.Next)
	assert.Equal(t, activeChatID, bot.LiveChatID, "返信も新しいチャットへ送る")

	// 次のページからは、新しいチャットの発言をすべて返す。
	page, err = bot.ListMessages(t.Context(), page.Next)

	require.NoError(t, err)
	assert.Len(t, page.Messages, 2)
	assert.Zero(t, page.SkippedMessages)
	assert.Equal(t, []string{endedChatID + "/old", activeChatID + "/", activeChatID + "/next"}, *requests)
}

// 返信側が先に切り替わりに気づいて保存したら、受信側は保存された ID と取得位置なしから始める。
func TestListMessagesFollowsStreamSwitchedByPoster(t *testing.T) {
	poster, _, store := newSwitchTestBot(t, nil, activeChatID)
	store.EXPECT().SwitchLiveChat(gomock.Any(), activeChatID).Return(nil)
	require.Error(t, poster.PostMessage(t.Context(), "hello"))
	require.Equal(t, activeChatID, poster.LiveChatID)

	receiver, requests, _ := newSwitchTestBot(t, map[string][]apiReply{activeChatID + "/": {twoMessages}}, activeChatID)
	page, err := receiver.ListMessages(t.Context(), repository.LiveChatPosition{LiveChatID: activeChatID, PageToken: ""})

	require.NoError(t, err)
	assert.Empty(t, page.Messages)
	assert.Equal(t, 2, page.SkippedMessages)
	assert.Equal(t, activeChatID, receiver.LiveChatID)
	assert.Equal(t, []string{activeChatID + "/"}, *requests)
}

// 取得している間に返信側が切り替え、受信側の保存が前のチャットの組に戻しても、次の取得でもう一度切り替わる。
func TestListMessagesSwitchesAgainAfterSavingEndedChatOverSwitch(t *testing.T) {
	bot, requests, store := newSwitchTestBot(t, map[string][]apiReply{
		endedChatID + "/old":  {twoMessages},
		endedChatID + "/next": {chatEnded},
		activeChatID + "/":    {twoMessages},
	}, activeChatID)
	saved := repository.LiveChatPosition{LiveChatID: endedChatID, PageToken: "old"}
	store.EXPECT().SwitchLiveChat(gomock.Any(), activeChatID).DoAndReturn(func(_ context.Context, id string) error {
		saved = repository.LiveChatPosition{LiveChatID: id, PageToken: ""}
		return nil
	}).Times(2)

	page, err := bot.ListMessages(t.Context(), saved)
	require.NoError(t, err)
	assert.Len(t, page.Messages, 2)
	require.NoError(t, store.SwitchLiveChat(t.Context(), activeChatID)) // 取得している間の、返信側の切り替え
	require.Equal(t, activeChatID, saved.LiveChatID)
	saved = page.Next // 受信側の保存

	page, err = bot.ListMessages(t.Context(), saved)

	require.NoError(t, err)
	assert.Equal(t, 2, page.SkippedMessages)
	assert.Equal(t, repository.LiveChatPosition{LiveChatID: activeChatID, PageToken: "next"}, page.Next)
	assert.Equal(t, repository.LiveChatPosition{LiveChatID: activeChatID, PageToken: ""}, saved)
	assert.Equal(t, []string{endedChatID + "/old", endedChatID + "/next", activeChatID + "/"}, *requests)
}

// 新しい ID に前のチャットの取得位置が付いて保存されていたら、拒否された取得位置だけを捨てて受信を再開する。
func TestListMessagesRecoversFromPageTokenOfAnotherChat(t *testing.T) {
	bot, requests, store := newSwitchTestBot(t, map[string][]apiReply{
		activeChatID + "/old": {pageTokenInvalid, pageTokenInvalid},
		activeChatID + "/":    {twoMessages},
	}, activeChatID)
	store.EXPECT().SwitchLiveChat(gomock.Any(), activeChatID).Return(nil)

	page, err := bot.ListMessages(t.Context(), repository.LiveChatPosition{LiveChatID: activeChatID, PageToken: "old"})

	require.NoError(t, err)
	assert.Empty(t, page.Messages)
	assert.Equal(t, 2, page.SkippedMessages)
	assert.Equal(t, repository.LiveChatPosition{LiveChatID: activeChatID, PageToken: "next"}, page.Next)
	assert.Equal(t, []string{activeChatID + "/old", activeChatID + "/old", activeChatID + "/"}, *requests)
}

// 同じ配信での一時的な失敗では、取得位置を捨てない。直れば同じ位置の発言をそのまま返す。
func TestListMessagesKeepsPageTokenOnFailuresOfSameStream(t *testing.T) {
	failures := map[string]apiReply{
		"頻度の上限":   {http.StatusForbidden, "rateLimitExceeded"},
		"権限":      {http.StatusForbidden, "forbidden"},
		"見つからない":  {http.StatusNotFound, "liveChatNotFound"},
		"その他の400": {http.StatusBadRequest, "failedPrecondition"},
	}
	position := repository.LiveChatPosition{LiveChatID: activeChatID, PageToken: "saved"}
	for name, failure := range failures {
		t.Run(name, func(t *testing.T) {
			bot, requests, store := newSwitchTestBot(t, map[string][]apiReply{
				activeChatID + "/saved": {failure, failure, failure, twoMessages},
			}, activeChatID)
			store.EXPECT().SwitchLiveChat(gomock.Any(), activeChatID).Return(nil).Times(2)

			_, err := bot.ListMessages(t.Context(), position)
			var apiErr *googleapi.Error
			require.ErrorAs(t, err, &apiErr)

			page, err := bot.ListMessages(t.Context(), position)
			require.NoError(t, err)
			assert.Len(t, page.Messages, 2)
			assert.NotContains(t, *requests, activeChatID+"/")
		})
	}
}

// 配信が1つに決まらないときは、切り替えず、取得位置も捨てない。
func TestListMessagesDoesNotSwitchWhenActiveStreamIsAmbiguous(t *testing.T) {
	for name, active := range map[string][]string{"なし": nil, "複数": {activeChatID, "another-chat"}} {
		t.Run(name, func(t *testing.T) {
			bot, requests, _ := newSwitchTestBot(t, map[string][]apiReply{endedChatID + "/old": {chatEnded}}, active...)

			_, err := bot.ListMessages(t.Context(), repository.LiveChatPosition{LiveChatID: endedChatID, PageToken: "old"})

			require.Error(t, err)
			assert.Equal(t, endedChatID, bot.LiveChatID)
			assert.Equal(t, []string{endedChatID + "/old"}, *requests)
		})
	}
}
