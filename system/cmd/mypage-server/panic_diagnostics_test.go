package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// panicLine は、呼び出した行を記録してからpanicの値を返す。
func panicLine(line *int, value any) any {
	_, _, *line, _ = runtime.Caller(1)
	return value
}

func panicWithRequest(r *http.Request, line *int) {
	panic(panicLine(line, "DO_NOT_LOG\napp.modules/forged.secret(0x1)\n"+r.URL.String()+r.Header.Get("Authorization")))
}

func panicWithNilPointer(r *http.Request, line *int) {
	var missing *http.Request
	_, _, *line, _ = runtime.Caller(0)
	r.Method = missing.Method // 上の行のすぐ次に置く。
}

func panicAgain(_ *http.Request, line *int) {
	defer func() { panic(panicLine(line, recover())) }()
	panic("first")
}

func panicInDefer(_ *http.Request, line *int) {
	defer func() { panic(panicLine(line, "second")) }()
	panic("first")
}

// panicDeepInStandardLibrary は、標準ライブラリだけの呼び出しを64段より深く重ねた先でpanicする。
func panicDeepInStandardLibrary(*http.Request, *int) {
	var missing *bytes.Reader
	var reader io.Reader = missing
	for range 100 {
		reader = io.TeeReader(reader, io.Discard)
	}
	reader.Read(make([]byte, 1)) //nolint:errcheck // Always panics.
}

func postSecret(t *testing.T, client *http.Client, url string) error {
	t.Helper()
	// POSTは、接続が切れてもクライアントが自動で送り直さない。
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/api/auth/youtube/callback?code=code-secret", nil)
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer token-secret")
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("post to panicking handler: %w", err)
	}
	response.Body.Close() //nolint:errcheck // The caller requires an aborted connection and fails.
	return nil
}

func TestHTTPPanicLogHasOnlyFixedCodeLocation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		panic    func(*http.Request, *int)
		function string
		offset   int
	}{
		{"value", panicWithRequest, "panicWithRequest", 0},
		{"runtime error", panicWithNilPointer, "panicWithNilPointer", 1},
		{"panic again after recover", panicAgain, "panicAgain.func1", 0},
		{"panic in defer", panicInDefer, "panicInDefer.func1", 0},
		{"deep standard library stack", panicDeepInStandardLibrary, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := make(lineWriter, 4)
			var line int
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { tc.panic(r, &line) }))
			server.Config.ErrorLog = log.New(newPanicDiagnosticWriter(t.Context(), log.New(lines, "", 0)), "", 0)
			server.Start()
			defer server.Close()
			require.Error(t, postSecret(t, server.Client(), server.URL))
			logged := lines.next(t)
			want := "unknown"
			if tc.function != "" {
				want = fmt.Sprintf("app.modules/cmd/mypage-server.%s(panic_diagnostics_test.go:%d)", tc.function, line+tc.offset)
			}
			require.Equal(t, "mypage_http_panic at="+want+"\n", logged)
			require.Empty(t, lines, "only one line per panic")
		})
	}
}

func TestHTTPServerErrorsOtherThanPanicStayUnlogged(t *testing.T) {
	locations := make(chan string, 1)
	logger := log.New(panicDiagnosticWriter{locations: locations}, "", 0)
	logger.Print("http: TLS handshake error from 192.0.2.1:1234: DO_NOT_LOG")
	require.Empty(t, locations)
}

func TestBlockedPanicLogDelaysNeitherConnectionsNorShutdown(t *testing.T) {
	writer := blockedDiagnosticWriter{entered: make(chan struct{}, 1), release: make(chan struct{})}
	defer close(writer.release)
	diagnostics := newPanicDiagnosticWriter(t.Context(), log.New(writer, "", 0))
	server := &http.Server{
		Handler:           http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("synthetic") }),
		ReadHeaderTimeout: time.Second,
		ErrorLog:          log.New(diagnostics, "", 0),
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	stopped := make(chan error, 1)
	go func() {
		stopped <- serveHTTP(ctx, server, func() error { return server.Serve(listener) }, 2*time.Second)
	}()
	// 応答の打ち切りを待てずに時間切れになったら、下のNotErrorIsで失敗する。
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{}}
	url := "http://" + listener.Addr().String()
	abort := func() {
		t.Helper()
		err := postSecret(t, client, url)
		require.Error(t, err)
		require.NotErrorIs(t, err, context.DeadlineExceeded, "blocked log delayed the connection")
	}
	abort()
	select {
	case <-writer.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("diagnostic worker did not receive the panic")
	}
	for range cap(diagnostics.locations) + 8 {
		abort()
	}
	require.Len(t, diagnostics.locations, cap(diagnostics.locations), "excess panics must be dropped")
	stop()
	select {
	case err := <-stopped:
		require.NoError(t, err, "blocked log delayed the shutdown")
	case <-time.After(5 * time.Second):
		t.Fatal("blocked log prevented the shutdown")
	}
}
