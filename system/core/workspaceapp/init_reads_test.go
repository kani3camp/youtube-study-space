package workspaceapp

import (
	"context"
	"net"
	"path"
	"sync"
	"testing"

	"cloud.google.com/go/firestore/apiv1/firestorepb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
	"google.golang.org/grpc"

	"app.modules/core/repository"
	"app.modules/core/utils"
)

// readRecordingFirestore は、読み取りの要求を記録し、どの文書も空の文書として、どの検索も0件として返す Firestore。
type readRecordingFirestore struct {
	firestorepb.UnimplementedFirestoreServer
	mu    sync.Mutex
	reads []string // 文書は名前、検索は「query コレクション名」
	// commits は、届いた書き込み。受け取らなくても、入る分だけ残して応答は続ける。
	commits chan *firestorepb.CommitRequest
}

func (f *readRecordingFirestore) record(read string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, read)
}

func (f *readRecordingFirestore) BeginTransaction(context.Context, *firestorepb.BeginTransactionRequest) (*firestorepb.BeginTransactionResponse, error) {
	return &firestorepb.BeginTransactionResponse{Transaction: []byte("transaction")}, nil
}

func (f *readRecordingFirestore) Commit(_ context.Context, request *firestorepb.CommitRequest) (*firestorepb.CommitResponse, error) {
	select {
	case f.commits <- request:
	default:
	}
	return &firestorepb.CommitResponse{}, nil
}

// newOf は、引数と同じ型のゼロ値を返す。
func newOf[T any](*T) *T { return new(T) }

func (f *readRecordingFirestore) BatchGetDocuments(request *firestorepb.BatchGetDocumentsRequest, stream firestorepb.Firestore_BatchGetDocumentsServer) error {
	for _, name := range request.GetDocuments() {
		f.record(path.Base(name))
		document := &firestorepb.Document{Name: name}
		document.CreateTime = newOf(document.GetCreateTime())
		document.UpdateTime = newOf(document.GetUpdateTime())
		response := &firestorepb.BatchGetDocumentsResponse{Result: &firestorepb.BatchGetDocumentsResponse_Found{Found: document}}
		response.ReadTime = newOf(response.GetReadTime())
		if err := stream.Send(response); err != nil {
			return err //nolint:wrapcheck // gRPC の応答の失敗をそのまま返す。
		}
	}
	return nil
}

func (f *readRecordingFirestore) RunQuery(request *firestorepb.RunQueryRequest, _ firestorepb.Firestore_RunQueryServer) error {
	f.record("query " + request.GetStructuredQuery().GetFrom()[0].GetCollectionId())
	return nil
}

func startReadRecordingFirestore(t *testing.T) *readRecordingFirestore {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	fake := &readRecordingFirestore{commits: make(chan *firestorepb.CommitRequest, 8)}
	server := grpc.NewServer()
	firestorepb.RegisterFirestoreServer(server, fake)
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		assert.NoError(t, <-served)
	})
	t.Setenv("FIRESTORE_EMULATOR_HOST", listener.Addr().String())
	t.Setenv("GOOGLE_CLOUD_PROJECT", "test-project")
	return fake
}

// 初期化は、認証設定と定数を1回ずつ読む。メニューは、チャットを扱う Bot の初期化だけが読む。
func TestNewWorkspaceApp_ReadsOnlyWhatTheEntryPointNeeds(t *testing.T) {
	configReads := []string{repository.CredentialsConfigDocName, repository.SystemConstantsConfigDocName}
	for _, tt := range []struct {
		name  string
		build func(ctx context.Context) (*WorkspaceApp, error)
		want  []string
	}{
		{"メニューなし", func(ctx context.Context) (*WorkspaceApp, error) {
			return NewWorkspaceAppWithoutMenu(ctx, option.WithoutAuthentication())
		}, configReads},
		{"Bot", func(ctx context.Context) (*WorkspaceApp, error) {
			return NewWorkspaceApp(ctx, false, option.WithoutAuthentication())
		}, append(append([]string{}, configReads...), "query "+repository.MENU)},
		{"接続先を固定した Bot", func(ctx context.Context) (*WorkspaceApp, error) {
			return NewWorkspaceAppForProject(ctx, "test-project", option.WithoutAuthentication())
		}, append(append([]string{}, configReads...), "query "+repository.MENU)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fake := startReadRecordingFirestore(t)

			app, err := tt.build(t.Context())

			require.NoError(t, err)
			app.CloseFirestoreClient()
			assert.Equal(t, tt.want, fake.reads)
		})
	}
}

// メニューを読まずに作った WorkspaceApp は、メニューが0件のときと同じ返信をせず、エラーで止まる。
func TestWorkspaceAppWithoutMenu_FailsWhereMenuIsNeeded(t *testing.T) {
	startReadRecordingFirestore(t)
	app, err := NewWorkspaceAppWithoutMenu(t.Context(), option.WithoutAuthentication())
	require.NoError(t, err)
	defer app.CloseFirestoreClient()
	chat := &banningChatBot{}
	app.LiveChatBot = chat

	for _, command := range []string{utils.OrderCommand + " 1", utils.InCommand, "こんにちは"} {
		err = app.ProcessMessage(t.Context(), NGWordConfig{}, command, "user-id", "利用者", "", false, false, false)
		require.ErrorIs(t, err, ErrMenuNotLoaded, command)
	}
	assert.Zero(t, chat.posts)
	_, err = app.GetMenuItemByNumber(1)
	require.ErrorIs(t, err, ErrMenuNotLoaded)
}
