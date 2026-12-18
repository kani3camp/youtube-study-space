package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"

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
	"app.modules/core/workspaceapp"
	"app.modules/core/youtubebot"
)

func TestDecideDevTreatAllChatAsMembers(t *testing.T) {
	const dev, prod = "test-youtube-study-space", "youtube-study-space"
	tests := []struct {
		name        string
		envValue    string
		credentials string
		firestore   string
		want        devMembersDecision
	}{
		{"環境変数が未設定ならDEVでも何もしない", "", dev, dev, devMembersNotRequested},
		{"環境変数が未設定なら本番でも何もしない", "", prod, prod, devMembersNotRequested},
		{"正しい値で認証情報も接続先もDEVなら有効", "true", dev, dev, devMembersEnabled},
		{"認証情報がDEVでも接続先が本番なら無効", "true", dev, prod, devMembersIgnoredProject},
		{"認証情報がDEVでも接続先が別のプロジェクトなら無効", "true", dev, "another-project", devMembersIgnoredProject},
		{"認証情報がDEVでも接続先が空なら無効", "true", dev, "", devMembersIgnoredProject},
		{"接続先がDEVでも認証情報が本番なら無効", "true", prod, dev, devMembersIgnoredProject},
		{"接続先がDEVでも認証情報が空なら無効", "true", "", dev, devMembersIgnoredProject},
		{"認証情報も接続先も本番なら無効", "true", prod, prod, devMembersIgnoredProject},
		{"認証情報も接続先も空なら無効", "true", "", "", devMembersIgnoredProject},
		{"DEVのプロジェクトIDに似た別のIDは無効", "true", dev + "-2", dev + "-2", devMembersIgnoredProject},
		{"誤った値はDEVでも無効", "false", dev, dev, devMembersIgnoredInvalidValue},
		{"1は受け付けない", "1", dev, dev, devMembersIgnoredInvalidValue},
		{"yesは受け付けない", "yes", dev, dev, devMembersIgnoredInvalidValue},
		{"大文字違いは受け付けない", "True", dev, dev, devMembersIgnoredInvalidValue},
		{"全部大文字は受け付けない", "TRUE", dev, dev, devMembersIgnoredInvalidValue},
		{"前後の空白は受け付けない", " true ", dev, dev, devMembersIgnoredInvalidValue},
		{"空白だけは未設定ではなく誤った値", " ", dev, dev, devMembersIgnoredInvalidValue},
		{"誤った値は本番でも無効", "yes", prod, prod, devMembersIgnoredInvalidValue},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, decideDevTreatAllChatAsMembers(tt.envValue, tt.credentials, tt.firestore))
		})
	}
}

func TestConfigureDevTreatAllChatAsMembers(t *testing.T) {
	const dev, prod = "test-youtube-study-space", "youtube-study-space"
	ctx := t.Context()
	getter := func(projectID string, err error, calls *int) projectIDGetter {
		return func(context.Context) (string, error) {
			*calls++
			return projectID, err
		}
	}

	tests := []struct {
		name          string
		envValue      string
		credentials   string
		credentialErr error
		firestore     string
		firestoreErr  error
		want          bool
	}{
		{name: "未設定なら無効", envValue: "", credentials: dev, firestore: dev},
		{name: "誤った値なら無効", envValue: "yes", credentials: dev, firestore: dev},
		{name: "認証情報も接続先もDEVなら有効", envValue: "true", credentials: dev, firestore: dev, want: true},
		{name: "接続先が本番なら無効", envValue: "true", credentials: dev, firestore: prod},
		{name: "認証情報が本番なら無効", envValue: "true", credentials: prod, firestore: dev},
		{name: "認証情報のプロジェクトIDを取れなければ無効", envValue: "true", credentials: dev, credentialErr: errors.New("no credentials"), firestore: dev},
		{name: "接続先のプロジェクトIDを取れなければ無効", envValue: "true", credentials: dev, firestore: dev, firestoreErr: errors.New("no client")},
		{name: "接続先が空なら無効", envValue: "true", credentials: dev, firestore: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var credentialCalls, firestoreCalls int
			got := configureDevTreatAllChatAsMembers(ctx, tt.envValue,
				getter(tt.credentials, tt.credentialErr, &credentialCalls),
				getter(tt.firestore, tt.firestoreErr, &firestoreCalls))
			assert.Equal(t, tt.want, got)
			if tt.envValue != "true" {
				assert.Zero(t, credentialCalls, "有効にする値でなければ接続先を調べない")
				assert.Zero(t, firestoreCalls)
			}
		})
	}
}

// Firestore の接続先は GOOGLE_CLOUD_PROJECT が認証情報より優先されるため、認証情報が DEV でも、
// 実際に接続したクライアントが DEV を向いているとは限らない。実際の SDK のクライアントで、接続先まで DEV のときだけ有効になることを確かめる。
func TestConfigureDevTreatAllChatAsMembersUsesConnectedFirestoreProject(t *testing.T) {
	const dev, other = "test-youtube-study-space", "another-project"
	tests := []struct {
		name                   string
		credentialsProjectID   string
		googleCloudProjectEnv  string
		wantConnectedProjectID string
		want                   bool
	}{
		{"認証情報も接続先もDEVなら有効", dev, "", dev, true},
		{"GOOGLE_CLOUD_PROJECTもDEVなら有効", dev, dev, dev, true},
		{"認証情報がDEVでもGOOGLE_CLOUD_PROJECTが別のプロジェクトなら無効", dev, other, other, false},
		{"認証情報が別のプロジェクトでGOOGLE_CLOUD_PROJECTがDEVなら無効", other, dev, dev, false},
		{"認証情報が別のプロジェクトなら無効", other, "", other, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			t.Setenv("FIRESTORE_EMULATOR_HOST", "")
			t.Setenv("GOOGLE_CLOUD_PROJECT", tt.googleCloudProjectEnv)
			//nolint:staticcheck // 本番の起動（Init）と同じ、ファイルからの認証情報の読み込み方を使う。ファイルはテストが作るダミー。
			clientOption := option.WithCredentialsFile(writeDummyServiceAccountFile(t, tt.credentialsProjectID))

			store, err := repository.NewFirestoreController(ctx, clientOption)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, store.FirestoreClient().Close()) })

			connected, err := connectedFirestoreProjectID(store.FirestoreClient())
			require.NoError(t, err)
			require.Equal(t, tt.wantConnectedProjectID, connected, "SDK が実際に選んだ接続先")

			got := configureDevTreatAllChatAsMembersForConnection(ctx, "true", clientOption, store.FirestoreClient())
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestConnectedFirestoreProjectIDRejectsMissingClient(t *testing.T) {
	_, err := connectedFirestoreProjectID(nil)
	assert.Error(t, err)
}

// writeDummyServiceAccountFile は、外部へ通信しないダミーのサービスアカウント認証情報ファイルを作る。
func writeDummyServiceAccountFile(t *testing.T, projectID string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	credentials, err := json.Marshal(map[string]string{
		"type":           "service_account",
		"project_id":     projectID,
		"private_key_id": "dummy",
		"private_key":    string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"client_email":   "dummy@" + projectID + ".iam.gserviceaccount.com",
		"client_id":      "1",
		"token_uri":      "https://127.0.0.1.invalid/token",
	})
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "credentials.json")
	require.NoError(t, os.WriteFile(path, credentials, 0o600))
	return path
}

func TestChatAuthorIsMember(t *testing.T) {
	tests := []struct {
		name      string
		apiMember bool
		isOwner   bool
		treatAll  bool
		want      bool
	}{
		{"無効なら非メンバーはAPIの値のまま非メンバー", false, false, false, false},
		{"無効ならメンバーはAPIの値のままメンバー", true, false, false, true},
		{"無効でもオーナーはメンバー", false, true, false, true},
		{"有効なら非メンバーもメンバー", false, false, true, true},
		{"有効ならメンバーはメンバーのまま", true, false, true, true},
		{"有効でもオーナーはメンバー", false, true, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, chatAuthorIsMember(tt.apiMember, tt.isOwner, tt.treatAll))
		})
	}
}

// メンバーでない発言者が `/1`（メンバー席への入室）を送ったとき、全員をメンバー扱いにする設定の有無で結果が分かれる。
func TestPollLiveChatPageMemberSeatEntryDependsOnTreatAllChatAsMembers(t *testing.T) {
	const (
		liveChatID  = "live-chat-id"
		userID      = "non-member-channel-id"
		displayName = "non member"
	)
	require.NoError(t, i18n.LoadLocaleFolderFS())

	tests := []struct {
		name                  string
		treatAllChatAsMembers bool
		wantReplyContains     string
		wantReplyEquals       string
		wantMemberSeatCreated bool
	}{
		{
			name:                  "無効ならメンバー席への入室は断られる",
			treatAllChatAsMembers: false,
			wantReplyEquals:       i18nmsg.CommandInMemberSeatForbidden(displayName),
		},
		{
			name:                  "有効ならメンバー席に入室できる",
			treatAllChatAsMembers: true,
			wantReplyContains:     "1番席",
			wantMemberSeatCreated: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()

			var mu sync.Mutex
			var posted []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.Method {
				case http.MethodGet:
					err := json.NewEncoder(w).Encode(youtube.LiveChatMessageListResponse{
						NextPageToken:         "next",
						PollingIntervalMillis: 2000,
						Items: []*youtube.LiveChatMessage{{
							Id: "message-id",
							Snippet: &youtube.LiveChatMessageSnippet{
								Type:               youtubebot.TextMessageEvent,
								TextMessageDetails: &youtube.LiveChatTextMessageDetails{MessageText: "/1"},
							},
							// IsChatSponsor は立てない（YouTube 上ではメンバーでない発言者）。
							AuthorDetails: &youtube.LiveChatMessageAuthorDetails{ChannelId: userID, DisplayName: displayName},
						}},
					})
					assert.NoError(t, err)
				case http.MethodPost:
					var message youtube.LiveChatMessage
					if assert.NoError(t, json.NewDecoder(r.Body).Decode(&message)) &&
						assert.NotNil(t, message.Snippet) && assert.NotNil(t, message.Snippet.TextMessageDetails) {
						mu.Lock()
						posted = append(posted, message.Snippet.TextMessageDetails.MessageText)
						mu.Unlock()
					}
					_, err := io.WriteString(w, `{}`)
					assert.NoError(t, err)
				default:
					t.Errorf("unexpected YouTube request method: %s", r.Method)
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			}))
			t.Cleanup(server.Close)
			service, err := youtube.NewService(ctx, option.WithEndpoint(server.URL+"/"), option.WithHTTPClient(server.Client()), option.WithoutAuthentication())
			require.NoError(t, err)

			ctrl := gomock.NewController(t)
			store := mockrepository.NewMockRepository(ctrl)
			db := mockrepository.NewMockDBClient(ctrl)
			store.EXPECT().FirestoreClient().Return(db).AnyTimes()
			db.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
					return f(ctx, &firestore.Transaction{})
				},
			).AnyTimes()
			store.EXPECT().UpdateLiveChatPosition(gomock.Any(), repository.LiveChatPosition{LiveChatID: liveChatID, PageToken: "next"}).Return(nil)
			store.EXPECT().ReadUser(gomock.Any(), gomock.Any(), userID).Return(repository.UserDoc{DefaultStudyMin: 60}, nil).AnyTimes()
			store.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), userID, gomock.Any()).
				Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
			if tt.wantMemberSeatCreated {
				store.EXPECT().ReadSeat(gomock.Any(), gomock.Any(), 1, true).Return(repository.SeatDoc{}, status.Error(codes.NotFound, ""))
				store.EXPECT().ReadSeatLimitsWHITEListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), userID, gomock.Any()).Return(nil, nil).AnyTimes()
				store.EXPECT().ReadSeatLimitsBLACKListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), userID, gomock.Any()).Return(nil, nil).AnyTimes()
				store.EXPECT().GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
				store.EXPECT().GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
				store.EXPECT().ReadSystemConstantsConfig(gomock.Any(), gomock.Any()).Return(repository.ConstantsConfigDoc{MemberMaxSeats: 10}, nil).AnyTimes()
				store.EXPECT().ReadGeneralSeats(gomock.Any()).Return(nil, nil).AnyTimes()
				store.EXPECT().ReadMemberSeats(gomock.Any()).Return(nil, nil).AnyTimes()
				store.EXPECT().CreateSeat(gomock.Any(), gomock.Any(), true).Return(nil)
				store.EXPECT().UpdateUserLastEnteredDate(gomock.Any(), userID, gomock.Any()).Return(nil)
				store.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
				store.EXPECT().UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(gomock.Any(), gomock.Any(), userID, true, gomock.Any()).Return(nil)
			}

			app := &workspaceapp.WorkspaceApp{
				Configs: &workspaceapp.Configs{Constants: repository.ConstantsConfigDoc{
					YoutubeMembershipEnabled: true,
					MaxSeats:                 10,
					MemberMaxSeats:           10,
					DefaultWorkTimeMin:       60,
					MinWorkTimeMin:           5,
					MaxWorkTimeMin:           360,
				}},
				Repository:  store,
				LiveChatBot: &youtubebot.YoutubeLiveChatBot{LiveChatID: liveChatID, BotYoutubeService: service},
			}

			_, err = pollOnce(ctx, app, workspaceapp.NGWordConfig{}, tt.treatAllChatAsMembers, repository.LiveChatPosition{LiveChatID: liveChatID, PageToken: "page-token"})
			require.NoError(t, err)

			mu.Lock()
			defer mu.Unlock()
			require.Len(t, posted, 1)
			if tt.wantReplyEquals != "" {
				assert.Equal(t, tt.wantReplyEquals, posted[0])
			}
			if tt.wantReplyContains != "" {
				assert.Contains(t, posted[0], tt.wantReplyContains)
				assert.NotEqual(t, i18nmsg.CommandInMemberSeatForbidden(displayName), posted[0])
			}
		})
	}
}

// memberRecordingChatApp は、ProcessMessage に渡されたメンバー判定を記録する chatApp。
type memberRecordingChatApp struct {
	fakeChatApp
	members []bool
}

func (a *memberRecordingChatApp) ProcessMessage(ctx context.Context, ngWordConfig workspaceapp.NGWordConfig, message, userID, displayName, profileImageURL string, isModerator, isOwner, isMember bool) error {
	a.members = append(a.members, isMember)
	return a.fakeChatApp.ProcessMessage(ctx, ngWordConfig, message, userID, displayName, profileImageURL, isModerator, isOwner, isMember)
}

// チャットのループは、全員をメンバー扱いにする設定の有無を、発言者の情報として ProcessMessage に渡す。
func TestChatLoopPassesMemberFlagToProcessMessage(t *testing.T) {
	for _, treatAll := range []bool{false, true} {
		t.Run(fmt.Sprintf("treatAllChatAsMembers=%t", treatAll), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stopCtx, stop := context.WithCancel(t.Context())
				defer stop()
				app := &memberRecordingChatApp{}
				app.list = func() ([]*youtube.LiveChatMessage, error) {
					stop()
					return textMessages("one"), nil // YouTube 上ではメンバーでない発言者
				}
				loop := newTestLoop(app)
				loop.treatAllChatAsMembers = treatAll

				loop.run(context.WithoutCancel(stopCtx), stopCtx)

				assert.Equal(t, []bool{treatAll}, app.members)
			})
		})
	}
}
