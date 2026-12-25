package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/api/option"
	"google.golang.org/api/youtube/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/repository"
	mockrepository "app.modules/core/repository/mocks"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp"
	"app.modules/core/youtubebot"
)

// hangingReplyYouTube は、hangs が true を返す投稿にだけ応答しない YouTube。発言は pages の順に1ページずつ返す。
type hangingReplyYouTube struct {
	t     *testing.T
	pages map[string][]string // 取得位置ごとの、!seat を送った利用者
	hangs func(post int) bool // post は、何件目の投稿か（1から）

	mu    sync.Mutex
	posts []string
}

func (y *hangingReplyYouTube) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	assert.Equal(y.t, "/youtube/v3/liveChat/messages", r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet {
		pageToken := r.URL.Query().Get("pageToken")
		response := youtube.LiveChatMessageListResponse{NextPageToken: pageToken + "+", PollingIntervalMillis: 2000}
		for _, user := range y.pages[pageToken] {
			message := textMessages(utils.SeatCommand)[0]
			message.AuthorDetails = &youtube.LiveChatMessageAuthorDetails{ChannelId: user, DisplayName: user}
			response.Items = append(response.Items, message)
		}
		assert.NoError(y.t, json.NewEncoder(w).Encode(response))
		return
	}

	var message youtube.LiveChatMessage
	assert.NoError(y.t, json.NewDecoder(r.Body).Decode(&message))
	y.mu.Lock()
	y.posts = append(y.posts, message.Snippet.TextMessageDetails.MessageText)
	post := len(y.posts)
	y.mu.Unlock()
	if y.hangs(post) {
		<-r.Context().Done()
		return
	}
	assert.NoError(y.t, json.NewEncoder(w).Encode(youtube.LiveChatMessage{}))
}

// newLoop は、本物の WorkspaceApp と YoutubeLiveChatBot を使う chatLoop を返す。利用者は誰も入室していない。
func (y *hangingReplyYouTube) newLoop() *chatLoop {
	server := httptest.NewTestServer(y.t, y)
	client := server.Client() // URL は最初の Client で決まる
	service, err := youtube.NewService(y.t.Context(), option.WithEndpoint(server.URL+"/"), option.WithHTTPClient(client), option.WithoutAuthentication())
	require.NoError(y.t, err)

	ctrl := gomock.NewController(y.t)
	store, db := mockrepository.NewMockRepository(ctrl), mockrepository.NewMockDBClient(ctrl)
	store.EXPECT().FirestoreClient().Return(db).AnyTimes()
	db.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
			return f(ctx, &firestore.Transaction{})
		}).AnyTimes()
	saved := repository.LiveChatPosition{LiveChatID: "live-chat-id", PageToken: "p"}
	store.EXPECT().ReadLiveChatPosition(gomock.Any()).DoAndReturn(
		func(context.Context) (repository.LiveChatPosition, error) { return saved, nil }).AnyTimes()
	store.EXPECT().UpdateLiveChatPosition(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, position repository.LiveChatPosition) error {
			saved = position
			return nil
		}).AnyTimes()
	store.EXPECT().ReadUser(gomock.Any(), gomock.Any(), gomock.Any()).Return(repository.UserDoc{}, nil).AnyTimes()
	store.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return(repository.SeatDoc{}, status.Error(codes.NotFound, "no seat")).AnyTimes()
	app := &workspaceapp.WorkspaceApp{
		Configs:     &workspaceapp.Configs{},
		Repository:  store,
		LiveChatBot: &youtubebot.YoutubeLiveChatBot{LiveChatID: "live-chat-id", BotYoutubeService: service, ChannelYoutubeService: service, FirestoreController: store},
	}
	app.LogOwnerMessages()
	return newTestLoop(app)
}

func repliesTo(users ...string) []string {
	replies := make([]string, len(users))
	for i, user := range users {
		replies[i] = i18nmsg.CommandNotEnter(user, utils.InCommand)
	}
	return replies
}

// 1件の返信の応答が止まっても、同じページの残りと次のページの発言を1回ずつ処理する。
func TestChatLoopKeepsServingOthersWhenOneReplyHangs(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	synctest.Test(t, func(t *testing.T) {
		yt := &hangingReplyYouTube{
			t: t, pages: map[string][]string{"p": {"a", "b"}, "p+": {"c"}},
			hangs: func(post int) bool { return post == 1 },
		}
		loop := yt.newLoop()
		stopCtx, stop := context.WithCancel(t.Context())
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			loop.run(t.Context(), stopCtx)
		}()

		time.Sleep(time.Minute)
		stop()
		<-finished

		assert.Equal(t, repliesTo("a", "b", "c"), yt.posts)
	})
}

// 返信の応答がすべて止まっていても、5件のページの処理中に受けた停止の合図で、強制終了せずに処理を終える。
func TestChatLoopStopsWithinDrainTimeoutWhenEveryReplyHangs(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	synctest.Test(t, func(t *testing.T) {
		users := []string{"a", "b", "c", "d", "e"}
		yt := &hangingReplyYouTube{t: t, pages: map[string][]string{"p": users}, hangs: func(int) bool { return true }}
		loop := yt.newLoop()
		stopCtx, stop := context.WithCancel(t.Context())
		finished, forced := make(chan struct{}), make(chan int, 1)
		signals := make(chan os.Signal, 2)
		go watchStopSignals(finished, signals, stop, func(code int) { forced <- code })
		go func() {
			defer close(finished)
			loop.run(t.Context(), stopCtx)
		}()

		time.Sleep(time.Second) // 1件目の返信が止まっている
		signals <- syscall.SIGTERM
		<-finished
		synctest.Wait()

		assert.Empty(t, forced, "強制終了している")
		assert.Equal(t, repliesTo(users...), yt.posts)
	})
}
