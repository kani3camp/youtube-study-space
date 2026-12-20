package entrytime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 評価した指示文と出力の形の組み合わせを固定する。変えるときは、発言の評価をやり直す。
func TestInstructionsAndSchemaAreTheEvaluatedOnes(t *testing.T) {
	sum := sha256.Sum256(append([]byte(instructions), answerSchema...))
	assert.Equal(t, "8aa83c911dd4a6eefe92c7b07da33a69670d884434640fc3358a5cfe0f7f770b", hex.EncodeToString(sum[:]))
}

func mustDetect(t *testing.T, workName string) Candidate {
	t.Helper()
	c, ok := Detect(workName, testMinMinutes, testMaxMinutes)
	require.True(t, ok)
	return c
}

func completed(t *testing.T, answer string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"status": "completed",
		"output": []any{map[string]any{"type": "message", "content": []any{map[string]any{"type": "output_text", "text": answer}}}},
	})
	require.NoError(t, err)
	return string(body)
}

// newTestReader は、handler を持つ偽のサーバーへ送る Reader を返す。
func newTestReader(t *testing.T, handler http.HandlerFunc) *Reader {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return NewReader("test-key", server.URL, nil)
}

func respondWith(t *testing.T, status int, body string) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, err := io.WriteString(w, body)
		assert.NoError(t, err)
	}
}

func TestRead_SendsOnlyTheWorkNameAndTheTimeExpression(t *testing.T) {
	// 環境変数で送信先や認証情報が変わらない。
	t.Setenv("OPENAI_BASE_URL", "http://127.0.0.1:1")
	t.Setenv("OPENAI_API_KEY", "other-key")
	t.Setenv("OPENAI_ORG_ID", "other-org")

	answer := completed(t, `{"leave_after_minutes": 35, "work_name": "漢検 <準1級>"}`)
	var got map[string]any
	reader := newTestReader(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/responses", r.URL.Path)
		assert.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("OpenAI-Organization"))
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&got))
		respondWith(t, http.StatusOK, answer)(w, r)
	})

	reading, ok, err := reader.Read(context.Background(), mustDetect(t, "漢検　<準1級> ３５分"))

	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, Reading{Minutes: 35, WorkName: "漢検 <準1級>", Expression: "35分"}, reading)
	assert.Equal(t, map[string]any{
		"model":             "gpt-6.1-terra",
		"reasoning":         map[string]any{"effort": "none"},
		"store":             false,
		"max_output_tokens": float64(300),
		"input": []any{
			map[string]any{"role": "developer", "content": instructions},
			map[string]any{"role": "user", "content": `{"typed_after_in": "漢検 <準1級> 35分", "time_expression": "35分"}`},
		},
		"text": map[string]any{"format": map[string]any{
			"type": "json_schema", "name": "leave_after", "strict": true,
			"schema": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []any{"leave_after_minutes", "work_name"},
				"properties": map[string]any{
					"leave_after_minutes": map[string]any{"type": []any{"integer", "null"}},
					"work_name":           map[string]any{"type": "string"},
				},
			},
		}},
	}, got)
}

func TestRead_AcceptsOnlyAnswersMadeFromTheOriginalWorkName(t *testing.T) {
	tests := []struct {
		name         string
		workName     string
		answer       string
		wantOK       bool
		wantWorkName string
	}{
		{"time_at_the_end", "漢検 35分", `{"leave_after_minutes": 35, "work_name": "漢検"}`, true, "漢検"},
		{"attached_short_words", "漢検を35分だけ復習", `{"leave_after_minutes": 35, "work_name": "漢検を復習"}`, true, "漢検を復習"},
		{"english_prepositions", "essay for about 40 minutes", `{"leave_after_minutes": 40, "work_name": "essay"}`, true, "essay"},
		{"brackets", "漢検（35分）", `{"leave_after_minutes": 35, "work_name": "漢検"}`, true, "漢検"},
		{"only_time", "35分", `{"leave_after_minutes": 35, "work_name": ""}`, true, ""},
		{"extra_spaces_are_collapsed", "漢検 35分 復習", `{"leave_after_minutes": 35, "work_name": " 漢検 \n 復習 "}`, true, "漢検 復習"},
		{"not_a_leaving_time", "35分の講義を見る", `{"leave_after_minutes": null, "work_name": "35分の講義を見る"}`, false, ""},
		{"different_minutes", "漢検 35分", `{"leave_after_minutes": 30, "work_name": "漢検"}`, false, ""},
		{"work_disappeared", "漢検 35分 復習", `{"leave_after_minutes": 35, "work_name": "漢検"}`, false, ""},
		{"new_words", "漢検 35分", `{"leave_after_minutes": 35, "work_name": "漢検の勉強"}`, false, ""},
		{"time_remains", "漢検 35分", `{"leave_after_minutes": 35, "work_name": "漢検 35分"}`, false, ""},
		{"reordered", "漢検 35分 復習", `{"leave_after_minutes": 35, "work_name": "復習 漢検"}`, false, ""},
		{"minutes_as_string", "漢検 35分", `{"leave_after_minutes": "35", "work_name": "漢検"}`, false, ""},
		{"null_work_name", "漢検 35分", `{"leave_after_minutes": 35, "work_name": null}`, false, ""},
		{"missing_key", "漢検 35分", `{"leave_after_minutes": 35}`, false, ""},
		{"other_key_instead", "漢検 35分", `{"leave_after_minutes": 35, "name": "漢検"}`, false, ""},
		{"extra_key", "漢検 35分", `{"leave_after_minutes": 35, "work_name": "漢検", "x": 1}`, false, ""},
		{"not_json", "漢検 35分", `35分です`, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := newTestReader(t, respondWith(t, http.StatusOK, completed(t, tt.answer)))
			reading, ok, err := reader.Read(context.Background(), mustDetect(t, tt.workName))
			malformed := []string{"minutes_as_string", "null_work_name", "missing_key", "other_key_instead", "extra_key", "not_json"}
			if slices.Contains(malformed, tt.name) {
				require.ErrorIs(t, err, ErrNoAnswer)
			} else {
				require.NoError(t, err, "使えない答えでも、届いていれば失敗に数えない")
			}
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.wantWorkName, reading.WorkName)
		})
	}
}

func TestRead_FailuresAreNotRetriedAndNotLogged(t *testing.T) {
	const secret = "漢検"
	errorBody := `{"error": {"message": "漢検 35分 is invalid", "type": "漢検", "code": "漢検", "param": "漢検"}}`
	tests := []struct {
		name    string
		status  int
		body    string
		wantLog string
	}{
		{"unauthorized", http.StatusUnauthorized, errorBody, `"http_status":401`},
		{"rate_limited", http.StatusTooManyRequests, errorBody, `"http_status":429`},
		{"server_error", http.StatusInternalServerError, errorBody, `"http_status":500`},
		{"incomplete", http.StatusOK, `{"status": "incomplete", "output": []}`, "entry_time_invalid_response"},
		{"refusal", http.StatusOK, `{"status": "completed", "output": [{"content": [{"type": "refusal", "refusal": "漢検"}]}]}`, "entry_time_invalid_response"},
		{"broken_body", http.StatusOK, `漢検`, "entry_time_invalid_response"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			calls := 0
			reader := newTestReader(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				respondWith(t, tt.status, tt.body)(w, r)
			})

			_, ok, err := reader.Read(context.Background(), mustDetect(t, "漢検 35分"))

			require.ErrorIs(t, err, ErrNoAnswer)
			assert.False(t, ok)
			assert.Equal(t, 1, calls)
			assert.Contains(t, logs.String(), tt.wantLog)
			assert.NotContains(t, logs.String(), secret)
		})
	}
}

func TestRead_DoesNotFollowRedirects(t *testing.T) {
	captureLogs(t)
	redirected := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected = true }))
	defer other.Close()
	reader := newTestReader(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	})

	_, ok, err := reader.Read(context.Background(), mustDetect(t, "漢検 35分"))

	require.ErrorIs(t, err, ErrNoAnswer)
	assert.False(t, ok)
	assert.False(t, redirected)
}

func TestRead_GivesUpWhenTheAnswerIsLate(t *testing.T) {
	logs := captureLogs(t)
	release := make(chan struct{})
	reader := newTestReader(t, func(http.ResponseWriter, *http.Request) { <-release })
	defer close(release)
	assert.Equal(t, 5*time.Second, reader.timeout)
	reader.timeout = 20 * time.Millisecond

	_, ok, err := reader.Read(context.Background(), mustDetect(t, "漢検 35分"))

	require.ErrorIs(t, err, ErrNoAnswer)
	assert.False(t, ok)
	assert.Contains(t, logs.String(), `"timeout":true`)
}

// captureLogs は、テストの間だけ process log を受け取る。
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}
