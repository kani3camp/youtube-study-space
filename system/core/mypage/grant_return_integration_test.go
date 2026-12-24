//go:build integration

package mypage

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDedicatedClientRecordIsReadFromServerOnlyDocument(t *testing.T) {
	ctx := context.Background()
	client, _ := cleanupMonitorEmulator(t)
	ref := client.Collection("mypage-maintenance").Doc("oauth-grant-return")
	_, err := ref.Delete(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { ref.Delete(context.Background()) }) //nolint:errcheck // 試験用の文書の片付け。
	read := FirestoreDedicatedClient(client)

	value, err := read(ctx)
	require.NoError(t, err)
	require.Empty(t, value, "文書がなければ専用と確かめていない")
	_, err = ref.Set(ctx, map[string]any{"dedicatedClientId": true})
	require.NoError(t, err)
	value, err = read(ctx)
	require.NoError(t, err)
	require.Empty(t, value, "文字列でない記録は使わない")
	_, err = ref.Set(ctx, map[string]any{"dedicatedClientId": syntheticOAuthClient})
	require.NoError(t, err)
	value, err = read(ctx)
	require.NoError(t, err)
	require.Equal(t, syntheticOAuthClient, value)

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = read(canceled)
	require.EqualError(t, err, errGrantReturn.Error(), "依存先のエラーの文面を渡さない")
}
