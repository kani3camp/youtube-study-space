package workspaceapp

import (
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
)

// 接続はできるのに応答が返らない Firestore でも、初期化が期限で失敗して次の試行や停止へ進めること。
func TestNewWorkspaceApp_GivesUpOnUnresponsiveFirestore(t *testing.T) {
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { assert.NoError(t, listener.Close()) }()
	t.Setenv("FIRESTORE_EMULATOR_HOST", listener.Addr().String())

	originalTimeout := initReadTimeout
	initReadTimeout = 100 * time.Millisecond
	t.Cleanup(func() { initReadTimeout = originalTimeout })

	done := make(chan error, 1)
	go func() {
		_, err := NewWorkspaceAppForProject(t.Context(), "test-project", option.WithoutAuthentication())
		done <- err
	}()
	select {
	case err := <-done:
		assert.ErrorContains(t, err, "ReadCredentialsConfig")
	case <-time.After(10 * time.Second):
		t.Fatal("initialization did not give up")
	}
}
