package workspaceapp

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
)

// firestoreProjectOf は、コントローラーが実際に使うプロジェクト ID をパスから取り出す。
func firestoreProjectOf(t *testing.T, projectID string) string {
	t.Helper()
	// 接続せずにクライアントを作れるよう、存在しないエミュレーターを指す。接続は最初の読み書きまで行われない。
	t.Setenv("FIRESTORE_EMULATOR_HOST", "127.0.0.1:1")
	controller, err := newFirestoreController(t.Context(), projectID, option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, controller.FirestoreClient().Close()) })
	path := controller.FirestoreClient().Collection("config").Path // projects/<ID>/databases/(default)/documents/config
	rest, ok := strings.CutPrefix(path, "projects/")
	require.True(t, ok, path)
	id, _, _ := strings.Cut(rest, "/")
	return id
}

// 照合済みのプロジェクトを渡したときは、環境変数 GOOGLE_CLOUD_PROJECT が食い違っていても、渡した ID に接続する。
func TestNewFirestoreControllerPinsExplicitProject(t *testing.T) {
	t.Setenv("GOOGLE_CLOUD_PROJECT", "other-project-from-env")

	assert.Equal(t, "verified-project", firestoreProjectOf(t, "verified-project"))
}

// 明示しないときは従来どおり、環境変数が優先される（ほかの入口の接続の決まり方は変えない）。
func TestNewFirestoreControllerDetectsProjectWhenNotPinned(t *testing.T) {
	t.Setenv("GOOGLE_CLOUD_PROJECT", "other-project-from-env")

	assert.Equal(t, "other-project-from-env", firestoreProjectOf(t, ""))
}
