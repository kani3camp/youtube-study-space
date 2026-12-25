package workspaceapp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bwmarrin/discordgo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"

	"app.modules/core/repository"
)

// オーナー向け・モデレーター向けのどの送り方でも、DEV では先頭に印が付き、本番と判定できないときは文面が変わらない。
func TestDiscordMessagesStartWithEnvironmentLabel(t *testing.T) {
	tests := map[string]struct {
		project string // 空なら接続先を判定できない
		label   string
	}{
		"DEV":    {repository.DevGCPProjectID, "【開発用】"},
		"本番":     {"youtube-study-space", ""},
		"判定できない": {"", ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var sent []string // "パス 本文"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Content string `json:"content"`
				}
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				sent = append(sent, r.URL.Path+" "+body.Content)
				w.Header().Set("Content-Type", "application/json")
				_, err := w.Write([]byte("{}"))
				assert.NoError(t, err)
			}))
			t.Cleanup(server.Close)
			previous := discordgo.EndpointChannels
			discordgo.EndpointChannels = server.URL + "/"
			t.Cleanup(func() { discordgo.EndpointChannels = previous })

			var client repository.DBClient
			if tt.project != "" {
				t.Setenv("FIRESTORE_EMULATOR_HOST", "127.0.0.1:1") // クライアントを作るだけで、通信はしない
				controller, err := repository.NewFirestoreControllerForProject(t.Context(), tt.project, option.WithoutAuthentication())
				require.NoError(t, err)
				t.Cleanup(func() { assert.NoError(t, controller.FirestoreClient().Close()) })
				client = controller.FirestoreClient()
			}
			bots, err := newDiscordBots(t.Context(), client, repository.CredentialsConfigDoc{
				DiscordOwnerBotToken: "synthetic", DiscordOwnerBotTextChannelID: "owner",
				DiscordSharedBotToken: "synthetic", DiscordSharedBotTextChannelID: "moderators", DiscordSharedBotLogChannelID: "log",
			})
			require.NoError(t, err)
			app := &WorkspaceApp{alertOwnerBot: bots.alertOwner, alertModeratorsBot: bots.alertModerators, logModeratorsBot: bots.logModerators}

			app.MessageToOwner(t.Context(), "a")
			require.NoError(t, app.MessageToOwnerOrError(t.Context(), "b"))
			app.MessageToOwnerWithError(t.Context(), "c", errors.New("failed"))
			require.NoError(t, app.MessageToModerators(t.Context(), "d"))
			require.NoError(t, app.LogToModerators(t.Context(), "e"))

			assert.Equal(t, []string{
				"/owner/messages " + tt.label + "a",
				"/owner/messages " + tt.label + "b",
				"/owner/messages " + tt.label + "c:\nfailed",
				"/moderators/messages " + tt.label + "d",
				"/log/messages " + tt.label + "e",
			}, sent)
		})
	}
}
