package youtubebot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/googleapi"
)

// 上限で断られた返信やブロックで、通らないと分かっているリクエストを重ねない。配信の一覧も取りに行かない。
func TestWritesDoNotPileUpRequestsOnUsageLimit(t *testing.T) {
	post := func(ctx context.Context, bot *YoutubeLiveChatBot) error { return bot.PostMessage(ctx, "hello") }
	ban := func(ctx context.Context, bot *YoutubeLiveChatBot) error { return bot.BanUser(ctx, "user-id") }
	const ok = ""
	for name, tt := range map[string]struct {
		reasons  []string // リクエストの順の、断る理由。ok は成功
		write    func(context.Context, *YoutubeLiveChatBot) error
		want     []string
		wantWait time.Duration
		wantErr  bool
	}{
		"割り当ての使い切りは送り直さない":               {[]string{"quotaExceeded"}, post, []string{"hello"}, 0, true},
		"1日の上限は送り直さない":                   {[]string{"dailyLimitExceeded"}, post, []string{"hello"}, 0, true},
		"送り直しで割り当てを使い切ったら終える":            {[]string{"backendError", "quotaExceeded"}, post, []string{"hello", "hello"}, 0, true},
		"速すぎると断られたら、待って1回だけ送り直して届く":      {[]string{"rateLimitExceeded", ok}, post, []string{"hello", "hello"}, rateLimitRetryWait, false},
		"待って送り直しても速すぎると断られたら終える":         {[]string{"userRateLimitExceeded", "rateLimitExceeded"}, post, []string{"hello", "hello"}, rateLimitRetryWait, true},
		"待って送り直した後は、ほかの理由で断られても終える":      {[]string{"rateLimitExceeded", "backendError"}, post, []string{"hello", "hello"}, rateLimitRetryWait, true},
		"送り直しで初めて速すぎると断られたら、待って1回だけ送り直す": {[]string{"backendError", "rateLimitExceeded", ok}, post, []string{"hello", "hello", "hello"}, rateLimitRetryWait, false},
		"割り当ての使い切りではブロックも繰り返さない":         {[]string{"quotaExceeded"}, ban, []string{"ban user-id"}, 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var got []string
				bot := newUsageLimitTestBot(t, func(w http.ResponseWriter, r *http.Request) {
					got = append(got, readWriteRequest(t, r))
					if !assert.LessOrEqual(t, len(got), len(tt.reasons), "余分なリクエスト: %s %s", r.Method, r.URL.Path) || tt.reasons[len(got)-1] != ok {
						writeGoogleAPIError(t, w, http.StatusForbidden, tt.reasons[min(len(got), len(tt.reasons))-1])
						return
					}
					writeResponseBody(t, w, `{}`)
				})
				started := time.Now()

				err := tt.write(t.Context(), bot)

				if tt.wantErr {
					var apiErr *googleapi.Error
					require.ErrorAs(t, err, &apiErr)
				} else {
					require.NoError(t, err)
				}
				assert.Equal(t, tt.want, got)
				assert.Equal(t, tt.wantWait, time.Since(started))
			})
		})
	}
}

// 送り直しを待つ間に Bot が止められたら、待たずに戻り、送り直さない。
func TestPostMessageStopsWaitingForRateLimitWhenCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		requests := 0
		bot := newUsageLimitTestBot(t, func(w http.ResponseWriter, _ *http.Request) {
			requests++
			writeGoogleAPIError(t, w, http.StatusForbidden, "rateLimitExceeded")
		})
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(rateLimitRetryWait/2, cancel)
		started := time.Now()

		err := bot.PostMessage(ctx, "hello")

		require.ErrorIs(t, err, context.Canceled)
		var apiErr *googleapi.Error
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, rateLimitRetryWait/2, time.Since(started))
		assert.Equal(t, 1, requests)
	})
}

func newUsageLimitTestBot(t *testing.T, handler http.HandlerFunc) *YoutubeLiveChatBot {
	t.Helper()
	server := httptest.NewTestServer(t, handler)
	server.Client() // URL は最初の Client で決まる
	service := newTestYouTubeService(t, server)
	return &YoutubeLiveChatBot{LiveChatID: "live-chat-id", BotYoutubeService: service, ChannelYoutubeService: service}
}
