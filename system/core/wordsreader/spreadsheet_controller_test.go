package wordsreader

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
)

func TestParseRows(t *testing.T) {
	const secret = "禁止語"
	tests := map[string]struct {
		row         []any
		wantChat    bool
		wantChannel bool
		wantProblem string // 空なら問題なし
	}{
		"発言だけに適用":       {row: []any{"TRUE", secret, "FALSE"}, wantChat: true},
		"チャンネル名にも適用":    {row: []any{"TRUE", secret, "TRUE"}, wantChat: true, wantChannel: true},
		"空の行":           {row: []any{}},
		"チェックだけの行":      {row: []any{"TRUE", "", "TRUE"}},
		"語のない短い行":       {row: []any{"FALSE"}},
		"無効な行":          {row: []any{"FALSE", secret, "FALSE"}},
		"無効な行は中身を見ない":   {row: []any{"FALSE", secret + "("}},
		"有効の列が空":        {row: []any{"", secret, "FALSE"}, wantProblem: "A列"},
		"有効の列が不正":       {row: []any{"はい", secret, "FALSE"}, wantProblem: "A列"},
		"有効の列が文字列でない":   {row: []any{true, secret, "FALSE"}, wantProblem: "A列"},
		"正規表現が文字列でない":   {row: []any{"TRUE", 12.0, "FALSE"}, wantProblem: "B列"},
		"チャンネル名の列がない":   {row: []any{"TRUE", secret}, wantProblem: "C列"},
		"チャンネル名の列が不正":   {row: []any{"TRUE", secret, secret}, wantProblem: "C列"},
		"壊れた正規表現":       {row: []any{"TRUE", secret + "(", "FALSE"}, wantProblem: "壊れています"},
		"空の文にも一致する正規表現": {row: []any{"TRUE", secret + "|", "FALSE"}, wantProblem: "空の文にも一致"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			// 問題のある行の前後の正しい行は、影響を受けない。
			list, problems := parseRows("01", [][]any{{"TRUE", "before", "TRUE"}, tt.row, {"TRUE", "after", "FALSE"}})

			want := List{Chat: []string{"before"}, Channel: []string{"before"}}
			if tt.wantChat {
				want.Chat = append(want.Chat, secret)
			}
			if tt.wantChannel {
				want.Channel = append(want.Channel, secret)
			}
			want.Chat = append(want.Chat, "after")
			assert.Equal(t, want, list)

			if tt.wantProblem == "" {
				assert.Empty(t, problems)
				return
			}
			require.Len(t, problems, 1)
			text := problems[0].String()
			assert.Contains(t, text, "シート「01」の3行目") // 見出しが1行目、before が2行目
			assert.Contains(t, text, tt.wantProblem)
			assert.NotContains(t, text, secret)
		})
	}
}

// fakeSheets は、Sheets API の代わりをする。titles はシート名、values は batchGet の応答の中身。
func fakeSheets(t *testing.T, titles []string, valuesStatus int, values string) (reader *SpreadsheetReader, ranges *[]string) {
	t.Helper()
	ranges = new([]string)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/values:batchGet") {
			*ranges = r.URL.Query()["ranges"]
			w.WriteHeader(valuesStatus)
			_, err := io.WriteString(w, values)
			assert.NoError(t, err)
			return
		}
		var sheets []map[string]any
		for _, title := range titles {
			sheets = append(sheets, map[string]any{"properties": map[string]any{"title": title}})
		}
		assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"sheets": sheets}))
	}))
	t.Cleanup(server.Close)
	reader, err := NewSpreadsheetReader(t.Context(), "sheet-id", "01", "02",
		option.WithEndpoint(server.URL+"/"), option.WithHTTPClient(server.Client()))
	require.NoError(t, err)
	return reader, ranges
}

func TestRead(t *testing.T) {
	reader, ranges := fakeSheets(t, []string{"説明", "01_block", "02_notify"}, http.StatusOK,
		`{"valueRanges":[{"values":[["TRUE","a","TRUE"],["TRUE","(","FALSE"]]},{"values":[["TRUE","b","FALSE"]]}]}`)

	words, err := reader.Read(t.Context())

	require.NoError(t, err)
	assert.Equal(t, []string{"'01_block'!A2:C999", "'02_notify'!A2:C999"}, *ranges)
	assert.Equal(t, List{Chat: []string{"a"}, Channel: []string{"a"}}, words.Block)
	assert.Equal(t, List{Chat: []string{"b"}}, words.Notification)
	require.Len(t, words.Problems, 1)
	assert.Equal(t, 3, words.Problems[0].Row)
}

// シートを複製したら、どちらを使うか分からないため問題にする。読むのは最後の1枚。
func TestReadReportsDuplicatedSheets(t *testing.T) {
	reader, ranges := fakeSheets(t, []string{"01_block", "01_block のコピー", "02_notify"}, http.StatusOK,
		`{"valueRanges":[{"values":[]},{"values":[]}]}`)

	words, err := reader.Read(t.Context())

	require.NoError(t, err)
	assert.Equal(t, "'01_block のコピー'!A2:C999", (*ranges)[0])
	require.Len(t, words.Problems, 1)
	assert.Contains(t, words.Problems[0].String(), "シート「01」: この文字で始まるシートが2枚あります")
}

// 片方のシートだけが読めないときも、読めた方だけの結果を返さない。
func TestReadFailsWhenEitherSheetIsUnavailable(t *testing.T) {
	tests := map[string]struct {
		titles []string
		status int
		values string
	}{
		"ブロックのシートがない":  {[]string{"02_notify"}, http.StatusOK, `{}`},
		"通知のシートがない":    {[]string{"01_block"}, http.StatusOK, `{}`},
		"値の取得の失敗":      {[]string{"01_block", "02_notify"}, http.StatusForbidden, `{"error":{"code":403}}`},
		"片方だけの応答":      {[]string{"01_block", "02_notify"}, http.StatusOK, `{"valueRanges":[{"values":[["TRUE","a","TRUE"]]}]}`},
		"片方が null の応答": {[]string{"01_block", "02_notify"}, http.StatusOK, `{"valueRanges":[{"values":[["TRUE","a","TRUE"]]},null]}`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			reader, _ := fakeSheets(t, tt.titles, tt.status, tt.values)

			words, err := reader.Read(t.Context())

			require.Error(t, err)
			assert.Equal(t, Words{}, words)
		})
	}
}

// 認証トークンの取得の応答が止まっても、Read に渡した ctx の期限で戻る。
func TestReadDeadlineCoversTokenRefresh(t *testing.T) {
	release := make(chan struct{})
	tokenRequested := make(chan struct{}, 10)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			tokenRequested <- struct{}{}
		}
		<-release
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	credentials, err := json.Marshal(map[string]string{
		"type":         "service_account",
		"project_id":   "synthetic",
		"client_email": "synthetic@example.invalid",
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"token_uri":    server.URL + "/token",
	})
	require.NoError(t, err)
	reader, err := NewSpreadsheetReader(t.Context(), "sheet-id", "01", "02",
		option.WithEndpoint(server.URL+"/"), option.WithAuthCredentialsJSON(option.ServiceAccount, credentials))
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = reader.Read(ctx)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 5*time.Second)
	assert.NotEmpty(t, tokenRequested)
}
