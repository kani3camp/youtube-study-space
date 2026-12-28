package main

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path"
	"reflect"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore/apiv1/firestorepb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
	"google.golang.org/api/youtube/v3"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/repository"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp"
	"app.modules/core/youtubebot"
)

// configuredFirestore は、定数がすべて設定済みで、ほかの文書は空、検索は0件の Firestore。
type configuredFirestore struct {
	firestorepb.UnimplementedFirestoreServer
}

func (configuredFirestore) BatchGetDocuments(request *firestorepb.BatchGetDocumentsRequest, stream firestorepb.Firestore_BatchGetDocumentsServer) error {
	now := timestamppb.Now()
	for _, name := range request.GetDocuments() {
		document := &firestorepb.Document{Name: name, CreateTime: now, UpdateTime: now}
		if path.Base(name) == repository.SystemConstantsConfigDocName {
			document.Fields = configuredConstants()
		}
		if err := stream.Send(&firestorepb.BatchGetDocumentsResponse{
			Result: &firestorepb.BatchGetDocumentsResponse_Found{Found: document}, ReadTime: now,
		}); err != nil {
			return err //nolint:wrapcheck // gRPC の応答の失敗をそのまま返す。
		}
	}
	return nil
}

func (configuredFirestore) RunQuery(*firestorepb.RunQueryRequest, firestorepb.Firestore_RunQueryServer) error {
	return nil
}

// configuredConstants は、すべての項目がゼロ値でない定数の文書を返す。
func configuredConstants() map[string]*firestorepb.Value {
	fields := map[string]*firestorepb.Value{}
	constants := reflect.TypeFor[repository.ConstantsConfigDoc]()
	for i := range constants.NumField() {
		field := constants.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("firestore"), ",")
		switch {
		case field.Type == reflect.TypeFor[time.Time]():
			fields[name] = &firestorepb.Value{ValueType: &firestorepb.Value_TimestampValue{TimestampValue: timestamppb.Now()}}
		case field.Type.Kind() == reflect.Bool:
			fields[name] = &firestorepb.Value{ValueType: &firestorepb.Value_BooleanValue{BooleanValue: true}}
		case field.Type.Kind() == reflect.String:
			fields[name] = &firestorepb.Value{ValueType: &firestorepb.Value_StringValue{StringValue: "configured"}}
		default:
			fields[name] = &firestorepb.Value{ValueType: &firestorepb.Value_IntegerValue{IntegerValue: 1}}
		}
	}
	return fields
}

func startConfiguredFirestore(t *testing.T) {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	firestorepb.RegisterFirestoreServer(server, configuredFirestore{})
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		assert.NoError(t, <-served)
	})
	t.Setenv(firestoreEmulatorHostEnv, listener.Addr().String())
	t.Setenv("GOOGLE_CLOUD_PROJECT", "test-project")
}

// Bot が作るどの WorkspaceApp でも、返信の全文が1件につき1行だけ端末のログに出る。
// チャットの処理と居座り防止は、起動のしかた（端末での確認の有無）ごとに別の作り方をするので、すべて確かめる。
func TestBotLogsReplyTextToTerminal(t *testing.T) {
	for name, tt := range map[string]struct {
		newApp     func(ctx context.Context, config bootConfig, unattended bool) (*workspaceapp.WorkspaceApp, error)
		unattended bool
	}{
		"チャットの処理":       {newChatApp, false},
		"チャットの処理（確認なし）": {newChatApp, true},
		"居座り防止":         {newSittingApp, false},
		"居座り防止（確認なし）":   {newSittingApp, true},
	} {
		t.Run(name, func(t *testing.T) {
			startConfiguredFirestore(t)
			youtubeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, err := w.Write([]byte(`{"id":"posted-message-id"}`))
				assert.NoError(t, err)
			}))
			t.Cleanup(youtubeServer.Close)
			service, err := youtube.NewService(t.Context(), option.WithEndpoint(youtubeServer.URL+"/"), option.WithHTTPClient(youtubeServer.Client()), option.WithoutAuthentication())
			require.NoError(t, err)

			app, err := tt.newApp(t.Context(), bootConfig{ctx: t.Context(), clientOption: option.WithoutAuthentication(), projectID: "test-project"}, tt.unattended)
			require.NoError(t, err)
			t.Cleanup(app.CloseFirestoreClient)
			liveChatBot, ok := app.LiveChatBot.(*youtubebot.YoutubeLiveChatBot)
			require.True(t, ok)
			liveChatBot.BotYoutubeService = service

			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{
				Level: slog.LevelDebug,
				ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
					if attr.Key == slog.TimeKey {
						return slog.Attr{}
					}
					return attr
				},
			})))
			defer slog.SetDefault(previous)

			app.MessageToLiveChat(t.Context(), "@視聴者さんが作業を始めました")         // PostMessage
			app.WelcomeNewMember(t.Context(), "live-chat-id", time.Now()) // PostMessageOnce

			assert.Equal(t,
				`level=INFO msg="sending a message to Youtube Live." message=@視聴者さんが作業を始めました`+"\n"+
					`level=INFO msg="sending a message to Youtube Live." message="`+i18nmsg.MembershipWelcome(utils.MemberInCommand)+`"`+"\n",
				logs.String())
		})
	}
}
