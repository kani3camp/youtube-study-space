package guardians

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/bwmarrin/discordgo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/api/option"

	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
)

// 初期化で読むのは認証設定の1回だけ。メニューや定数など、ほかの読み取りは mock が失敗させる。
func TestNewLiveStreamCheckerReadsOnlyCredentials(t *testing.T) {
	repo := mock_repository.NewMockRepository(gomock.NewController(t))
	repo.EXPECT().ReadCredentialsConfig(gomock.Any(), nil).Return(repository.CredentialsConfigDoc{}, nil).Times(1)
	repo.EXPECT().FirestoreClient().Return(nil)

	_, err := NewLiveStreamChecker(t.Context(), repo)

	require.NoError(t, err)
}

func TestNewLiveStreamCheckerKeepsCredentialsError(t *testing.T) {
	errRead := errors.New("synthetic failure")
	repo := mock_repository.NewMockRepository(gomock.NewController(t))
	repo.EXPECT().ReadCredentialsConfig(gomock.Any(), nil).Return(repository.CredentialsConfigDoc{}, errRead)

	_, err := NewLiveStreamChecker(t.Context(), repo)

	require.ErrorIs(t, err, errRead)
}

// watchFrom は、watch の記録と偽の YouTube を使いながら、接続先だけを client にする。
type watchFrom struct {
	*watch
	client repository.DBClient
}

func (w watchFrom) FirestoreClient() repository.DBClient { return w.client }

func (w watchFrom) ReadCredentialsConfig(context.Context, *firestore.Transaction) (repository.CredentialsConfigDoc, error) {
	return repository.CredentialsConfigDoc{
		DiscordOwnerBotToken: "synthetic-token", DiscordOwnerBotTextChannelID: "owner", BotActiveAt: w.botActiveAt,
	}, nil
}

// 初報・復旧・監視の再開・Bot の停止のどれも、DEV では先頭が印になり、本番と判定できないときは今までの文面のまま届く。
func TestLiveStreamNoticesStartWithEnvironmentLabel(t *testing.T) {
	tests := map[string]struct {
		project string // 空なら接続先を判定できない
		want    string
	}{
		"DEV":    {repository.DevGCPProjectID, "【開発用】配信監視: "},
		"本番":     {"youtube-study-space", "配信監視: "},
		"判定できない": {"", "配信監視: "},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var sent []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Content string `json:"content"`
				}
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				sent = append(sent, body.Content)
				w.Header().Set("Content-Type", "application/json")
				_, err := w.Write([]byte("{}"))
				assert.NoError(t, err)
			}))
			t.Cleanup(server.Close)
			previous := discordgo.EndpointChannels
			discordgo.EndpointChannels = server.URL + "/channels/"
			t.Cleanup(func() { discordgo.EndpointChannels = previous })

			repo := watchFrom{watch: newWatch(t)}
			if tt.project != "" {
				// Lambda と同じく、環境変数 GOOGLE_CLOUD_PROJECT から接続先を決めさせる。クライアントを作るだけで、通信はしない。
				t.Setenv("FIRESTORE_EMULATOR_HOST", "127.0.0.1:1")
				t.Setenv("GOOGLE_CLOUD_PROJECT", tt.project)
				controller, err := repository.NewFirestoreController(t.Context(), option.WithoutAuthentication())
				require.NoError(t, err)
				t.Cleanup(func() { assert.NoError(t, controller.FirestoreClient().Close()) })
				repo.client = controller.FirestoreClient()
			}
			run := func(s scene, minutes int) {
				repo.scene = s
				for range minutes {
					checker, err := NewLiveStreamChecker(t.Context(), repo)
					require.NoError(t, err)
					checker.youtubeOptions = repo.youtubeOptions()
					checker.now = func() time.Time { return repo.now }
					checker.Report(t.Context(), checker.Check(t.Context()))
					repo.now = repo.now.Add(time.Minute)
				}
			}

			run(noBroadcast, 40)
			run(healthy, 1)
			run(apiDown, 31)
			run(healthy, 1)
			repo.botActiveAt = repo.now
			run(healthy, 12)
			repo.botActiveAt = repo.now
			run(healthy, 1)

			for i, kind := range []string{
				"配信中のライブ配信が見つかりません。異常が5分", "配信中のライブ配信が見つかりません。異常が35分", "正常に戻りました",
				"監視ができていません", "監視を再開しました", "Bot が止まっているようです", "Bot がまた動き始めました",
			} {
				require.Greater(t, len(sent), i)
				assert.Regexp(t, "^"+tt.want+kind, sent[i])
			}
			assert.Len(t, sent, 7)
		})
	}
}
