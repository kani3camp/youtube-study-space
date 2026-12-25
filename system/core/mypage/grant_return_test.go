package mypage

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	syntheticAppProject   = "100000000001"
	syntheticOAuthProject = "100000000002"
	syntheticOAuthClient  = syntheticOAuthProject + "-synthetic.apps.googleusercontent.com"
)

type grantReturnFixture struct {
	provider *GoogleYouTubeOAuth
	grant    string
	channel  string
	revoke   func(*http.Request) (*http.Response, error)
	calls    []string
	failures int
	states   []bool
}

func newGrantReturnFixture(t *testing.T, clientID string) *grantReturnFixture {
	t.Helper()
	f := &grantReturnFixture{grant: syntheticGrant, channel: syntheticChannel}
	provider, err := NewGoogleYouTubeOAuth(clientID, "synthetic-secret", "https://example.invalid", &http.Client{Transport: providerTransport(func(r *http.Request) (*http.Response, error) {
		switch endpoint := r.URL.Scheme + "://" + r.URL.Host + r.URL.Path; endpoint {
		case "https://oauth2.googleapis.com/token":
			f.calls = append(f.calls, "exchange")
			return providerResponse(200, f.grant), nil
		case youtubeChannelsURL:
			f.calls = append(f.calls, "channel")
			return providerResponse(200, f.channel), nil
		case "https://oauth2.googleapis.com/revoke":
			f.calls = append(f.calls, "revoke")
			return f.revoke(r)
		default:
			return nil, errors.New("unexpected endpoint " + endpoint)
		}
	})})
	require.NoError(t, err)
	f.provider = provider
	f.revoke = func(*http.Request) (*http.Response, error) { return providerResponse(200, `{}`), nil }
	return f
}

// approve は、運営がclientIDを専用のクライアントだと記録した状態を作る。
func (f *grantReturnFixture) approve(clientID string) {
	f.approveBy(func(context.Context) (string, error) { return clientID, nil })
}

func (f *grantReturnFixture) approveBy(dedicated DedicatedClientReader) {
	f.provider.ReturnGrants(dedicated, syntheticAppProject, GrantReturnObserver{
		Enabled: func(on bool) { f.states = append(f.states, on) },
		Failed:  func() { f.failures++ },
	})
}

func TestGrantIsReturnedRightAfterChannelIsVerified(t *testing.T) {
	f := newGrantReturnFixture(t, syntheticOAuthClient)
	f.approve(syntheticOAuthClient)
	f.revoke = func(r *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Empty(t, r.URL.RawQuery, "トークンをURLに載せない")
		require.Empty(t, r.Header.Get("Authorization"))
		require.NoError(t, r.ParseForm())
		require.Equal(t, map[string][]string{"token": {"synthetic-access"}}, map[string][]string(r.PostForm))
		deadline, ok := r.Context().Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(deadline), grantReturnAttemptTimeout)
		return providerResponse(200, `{}`), nil
	}
	channels, err := f.provider.Resolve(context.Background(), "synthetic-code")
	require.NoError(t, err)
	require.Equal(t, "UCsynthetic0000000000001", channels[0].ID)
	require.Equal(t, []string{"exchange", "channel", "revoke"}, f.calls)
	require.Zero(t, f.failures)
	require.Equal(t, []bool{true}, f.states)
}

func TestGrantReturnRetriesOnceAndNeverBreaksVerification(t *testing.T) {
	refused := func() (*http.Response, error) { return providerResponse(400, `{"error":"synthetic-access"}`), nil }
	for _, tc := range []struct {
		name     string
		results  []func() (*http.Response, error)
		failures int
	}{
		{"second attempt succeeds", []func() (*http.Response, error){refused, func() (*http.Response, error) { return providerResponse(200, `{}`), nil }}, 0},
		{"both refused", []func() (*http.Response, error){refused, refused}, 1},
		{"transport failures", []func() (*http.Response, error){
			func() (*http.Response, error) { return nil, errors.New("synthetic-access") },
			func() (*http.Response, error) { return nil, errors.New("synthetic-access") },
		}, 1},
		{"redirects are not followed", []func() (*http.Response, error){
			func() (*http.Response, error) {
				r := providerResponse(302, "")
				r.Header.Set("Location", "https://example.invalid/steal")
				return r, nil
			},
			refused,
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGrantReturnFixture(t, syntheticOAuthClient)
			f.approve(syntheticOAuthClient)
			attempt := 0
			f.revoke = func(*http.Request) (*http.Response, error) {
				attempt++
				require.LessOrEqual(t, attempt, len(tc.results), "やり直しは1回だけ")
				return tc.results[attempt-1]()
			}
			channels, err := f.provider.Resolve(context.Background(), "synthetic-code")
			require.NoError(t, err)
			require.Len(t, channels, 1)
			require.Equal(t, len(tc.results), attempt)
			require.Equal(t, tc.failures, f.failures)
		})
	}
}

func TestGrantIsReturnedWhenVerificationFailsAfterExchange(t *testing.T) {
	for _, tc := range []struct{ name, grant, channel, code string }{
		{"no channel", syntheticGrant, `{"items":[]}`, "CHANNEL_UNAVAILABLE"},
		{"missing scope", `{"access_token":"synthetic-access","expires_in":3600,"token_type":"Bearer"}`, syntheticChannel, "OAUTH_SCOPE_INSUFFICIENT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGrantReturnFixture(t, syntheticOAuthClient)
			f.grant, f.channel = tc.grant, tc.channel
			f.approve(syntheticOAuthClient)
			_, err := f.provider.Resolve(context.Background(), "synthetic-code")
			require.Equal(t, tc.code, errorCode(err))
			require.Equal(t, "revoke", f.calls[len(f.calls)-1])
		})
	}
}

// 利用者がコールバックの途中で画面を閉じても、受け取った許可は返す。
func TestGrantReturnOutlivesClosedRequest(t *testing.T) {
	f := newGrantReturnFixture(t, syntheticOAuthClient)
	f.approve(syntheticOAuthClient)
	ctx, cancel := context.WithCancel(context.Background())
	f.revoke = func(r *http.Request) (*http.Response, error) {
		cancel()
		require.NoError(t, r.Context().Err())
		return providerResponse(200, `{}`), nil
	}
	_, err := f.provider.Resolve(ctx, "synthetic-code")
	require.NoError(t, err)
	require.Zero(t, f.failures)
}

// アプリ本体・Bot・マイページのクライアントの置き場所ごとの動き。
// Botのクライアントの場所はコードから分からないため、運営の記録がない限り、どの置き方でも返さない。
func TestGrantIsReturnedOnlyForClientRecordedAsDedicated(t *testing.T) {
	const (
		inApp      = syntheticAppProject + "-synthetic.apps.googleusercontent.com"
		otherInB   = syntheticOAuthProject + "-other.apps.googleusercontent.com"
		dedicatedC = "100000000003-synthetic.apps.googleusercontent.com"
	)
	for _, tc := range []struct {
		name, clientID, recorded string
		returned                 bool
	}{
		{"app=A bot=B mypage=B, not recorded", syntheticOAuthClient, "", false},
		{"app=A bot=B mypage=B, another client recorded", syntheticOAuthClient, dedicatedC, false},
		{"app=A bot=B mypage=B, neighbor client recorded", syntheticOAuthClient, otherInB, false},
		{"app=A bot=B mypage=C, not recorded", dedicatedC, "", false},
		{"app=A bot=B mypage=C, recorded", dedicatedC, dedicatedC, true},
		{"app=A bot=A mypage=C, recorded", dedicatedC, dedicatedC, true},
		{"app=A bot=A mypage=A, recorded by mistake", inApp, inApp, false},
		{"unreadable client ID, recorded", "synthetic-client", "synthetic-client", false},
		{"foreign host, recorded", syntheticOAuthClient + ".invalid", syntheticOAuthClient + ".invalid", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGrantReturnFixture(t, tc.clientID)
			f.approve(tc.recorded)
			_, err := f.provider.Resolve(context.Background(), "synthetic-code")
			require.NoError(t, err)
			want := []string{"exchange", "channel"}
			if tc.returned {
				want = append(want, "revoke")
			}
			require.Equal(t, want, f.calls)
			require.Equal(t, []bool{tc.returned}, f.states)
			require.Zero(t, f.failures)
		})
	}
	f := newGrantReturnFixture(t, syntheticOAuthClient)
	f.provider.ReturnGrants(func(context.Context) (string, error) { return syntheticOAuthClient, nil }, "", GrantReturnObserver{})
	_, err := f.provider.Resolve(context.Background(), "synthetic-code")
	require.NoError(t, err)
	require.Equal(t, []string{"exchange", "channel"}, f.calls, "アプリのプロジェクトが分からなければ返さない")
}

// 記録を読めないときは返さずに数える。記録を消すと、次のログインから止まる。
func TestGrantReturnFollowsTheRecordOnEveryLogin(t *testing.T) {
	f := newGrantReturnFixture(t, syntheticOAuthClient)
	recorded, readErr := syntheticOAuthClient, error(nil)
	f.approveBy(func(ctx context.Context) (string, error) {
		_, bounded := ctx.Deadline()
		require.True(t, bounded)
		return recorded, readErr
	})
	login := func() []string {
		f.calls = nil
		_, err := f.provider.Resolve(context.Background(), "synthetic-code")
		require.NoError(t, err)
		return f.calls
	}
	require.Contains(t, login(), "revoke")
	readErr = errors.New("synthetic private detail")
	require.NotContains(t, login(), "revoke")
	require.Equal(t, 1, f.failures)
	recorded, readErr = "", nil
	require.NotContains(t, login(), "revoke")
	require.NotContains(t, login(), "revoke")
	require.Equal(t, 1, f.failures)
	require.Equal(t, []bool{true, false}, f.states)
}
