package moderatorbot

import (
	"strings"
	"testing"
	"unicode/utf8"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"

	"app.modules/core/repository"
)

// brokenClient は、接続先を読み取れないクライアント。
type brokenClient struct{ repository.DBClient }

func (brokenClient) Doc(string) *firestore.DocumentRef { return nil }

// 印が付くのは DEV と確かめられたときだけ。本番と、判定できないときは付けない。
func TestEnvironmentLabel(t *testing.T) {
	t.Setenv("FIRESTORE_EMULATOR_HOST", "127.0.0.1:1") // クライアントを作るだけで、通信はしない
	clientFor := func(projectID string) repository.DBClient {
		controller, err := repository.NewFirestoreControllerForProject(t.Context(), projectID, option.WithoutAuthentication())
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, controller.FirestoreClient().Close()) })
		return controller.FirestoreClient()
	}
	tests := map[string]struct {
		client repository.DBClient
		want   string
	}{
		"DEV":        {clientFor("test-youtube-study-space"), "【開発用】"},
		"本番":         {clientFor("youtube-study-space"), ""},
		"知らないプロジェクト": {clientFor("another-project"), ""},
		"クライアントがない":  {nil, ""},
		"接続先を読み取れない": {brokenClient{}, ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, EnvironmentLabel(t.Context(), tt.client))
		})
	}
}

// 印を足したせいで Discord の1通の上限を超えない。印がなければ、長さによらず1文字も変えない。
func TestWithLabelKeepsDiscordLimit(t *testing.T) {
	text := func(n int) string { return strings.Repeat("勉", n) }

	assert.Equal(t, "【開発用】本文", withLabel(devLabel, "本文"))
	assert.Equal(t, devLabel+text(1995), withLabel(devLabel, text(1995)), "ちょうど上限なら切らない")
	for _, n := range []int{1996, 2000} {
		got := withLabel(devLabel, text(n))
		assert.Equal(t, 2000, utf8.RuneCountInString(got))
		assert.True(t, strings.HasPrefix(got, devLabel))
	}
	assert.Equal(t, devLabel+text(2001), withLabel(devLabel, text(2001)), "もとから長すぎる通知は、DEV でも本番と同じく断られる")
	for _, n := range []int{1, 2000, 2001} {
		assert.Equal(t, text(n), withLabel("", text(n)))
	}
}
