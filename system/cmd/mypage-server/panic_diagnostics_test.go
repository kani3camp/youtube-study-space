package main

import (
	"log"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHTTPPanicLogHasOnlyFixedCodeLocation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		panic func(*http.Request)
	}{
		{"value", func(r *http.Request) {
			panic("DO_NOT_LOG\napp.modules/forged.secret(0x1)\n" + r.URL.String() + r.Header.Get("Authorization"))
		}},
		{"runtime error", func(r *http.Request) {
			var missing *http.Request
			_ = missing.Method + r.Method
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := make(lineWriter, 4)
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { tc.panic(r) }))
			server.Config.ErrorLog = log.New(panicDiagnosticWriter{logger: log.New(lines, "", 0)}, "", 0)
			server.Start()
			defer server.Close()
			// POSTは、接続が切れてもクライアントが自動で送り直さない。
			request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/api/auth/youtube/callback?code=code-secret", nil)
			require.NoError(t, err)
			request.Header.Set("Authorization", "Bearer token-secret")
			response, err := server.Client().Do(request)
			if err == nil {
				response.Body.Close() //nolint:errcheck // The connection must have been aborted; the assertion below fails first.
			}
			require.Error(t, err)
			require.Regexp(t, `^mypage_http_panic at=app\.modules/cmd/mypage-server\.[\w.]+\(panic_diagnostics_test\.go:\d+\)\n$`, lines.next(t))
			require.Empty(t, lines, "only one line per panic")
		})
	}
}

func TestHTTPServerErrorsOtherThanPanicStayUnlogged(t *testing.T) {
	lines := make(lineWriter, 1)
	logger := log.New(panicDiagnosticWriter{logger: log.New(lines, "", 0)}, "", 0)
	logger.Print("http: TLS handshake error from 192.0.2.1:1234: DO_NOT_LOG")
	require.Empty(t, lines)
}
