// Package entrytime は、`!in 数学 30分` のように作業名へ書かれた時間が「退室までの時間」かを OpenAI の API に聞き、
// 作業名と時間に分ける。
//
// 守ること:
//   - 外部へ送るのは、作業名とその中の時間の表記だけ。名前・チャンネル ID などは受け取らない。
//   - 答えはそのまま信用しない。分はプログラムが読んだ値と一致し、作業名は元の作業名から時間と短い語を
//     除いただけのものに限る。外れたら「読み取れなかった」とする。
//   - 作業名・答え・提供元のエラー本文をログに出さない。
package entrytime

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/openai/openai-go/v2" // imported as openai
	"github.com/openai/openai-go/v2/option"

	"app.modules/core/openaiapi"
)

const (
	model           = "gpt-6.1-terra"
	reasoningEffort = "none"
	maxOutputTokens = 300
	// requestTimeout は、答えを待つ時間。過ぎたら読み取れなかったものとする。再試行はしない。
	requestTimeout = 5 * time.Second
)

// instructions と answerSchema は、架空の発言で評価した組み合わせ。評価し直さずに変えない。
var (
	//go:embed instructions.txt
	instructions string

	answerSchema = json.RawMessage(`{"additionalProperties": false, "properties": {"leave_after_minutes": {"type": ["integer", "null"]}, "work_name": {"type": "string"}}, "required": ["leave_after_minutes", "work_name"], "type": "object"}`)
)

// Reading は、作業名から読み取った、退室までの時間と残りの作業名。
type Reading struct {
	// Minutes は退室までの時間（分）。
	Minutes int
	// WorkName は、時間の表記を除いた作業名。時間だけが書かれていたときは空。
	WorkName string
	// Expression は、元の作業名にあった時間の表記。
	Expression string
}

// Reader は作業名を AI に読ませる。複数の goroutine から呼んでよい。
type Reader struct {
	client  openai.Client
	timeout time.Duration
}

// NewReader は Reader を作る。testBaseURL と httpClient はテストの差し替え用で、本番では空（nil）にする。
func NewReader(apiKey, testBaseURL string, httpClient option.HTTPClient) *Reader {
	return &Reader{client: openaiapi.NewClient(apiKey, testBaseURL, httpClient), timeout: requestTimeout}
}

var (
	errIncomplete    = errors.New("response is not completed")
	errInvalidAnswer = errors.New("answer does not have the expected shape")
)

// ErrNoAnswer は、失敗・時間切れ・不正な応答で、答えを受け取れなかったことを表す。
var ErrNoAnswer = errors.New("no answer from entry time AI")

// Read は、c の時間が退室までの時間かを AI に聞く。false のとき、呼び出し元は作業名をそのまま使って入室させる。
// 退室までの時間ではない、または答えを確かめられないときは false だけを返し、答えを受け取れなかったときは ErrNoAnswer も返す。
// 提供元の error は、送った内容を含み得るため返さない。
func (r *Reader) Read(ctx context.Context, c Candidate) (Reading, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	var body []byte
	if err := r.client.Post(ctx, "responses", newRequest(c), &body); err != nil {
		slog.WarnContext(ctx, "entry time request failed", openaiapi.FailureAttrs("entry_time_request_failed", err)...)
		return Reading{}, false, ErrNoAnswer
	}
	a, err := parseResponse(body)
	if err != nil {
		slog.WarnContext(ctx, "entry time response rejected", "error_class", "entry_time_invalid_response")
		return Reading{}, false, ErrNoAnswer
	}
	reading, ok := c.accept(a)
	return reading, ok, nil
}

// accept は答えを確かめ、使ってよければ Reading にする。
func (c Candidate) accept(a answer) (Reading, bool) {
	if a.minutes == nil || *a.minutes != c.Minutes || !c.canDerive(a.workName) {
		return Reading{}, false
	}
	return Reading{
		Minutes:    c.Minutes,
		WorkName:   strings.Join(strings.Fields(a.workName), " "),
		Expression: c.Expression,
	}, true
}

type request struct {
	Model           string         `json:"model"`
	Input           []inputMessage `json:"input"`
	Text            textConfig     `json:"text"`
	Reasoning       reasoning      `json:"reasoning"`
	Store           bool           `json:"store"`
	MaxOutputTokens int            `json:"max_output_tokens"`
}

type inputMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type reasoning struct {
	Effort string `json:"effort"`
}

type textConfig struct {
	Format textFormat `json:"format"`
}

type textFormat struct {
	Type   string          `json:"type"`
	Name   string          `json:"name"`
	Strict bool            `json:"strict"`
	Schema json.RawMessage `json:"schema"`
}

// newRequest は、作業名と時間の表記だけを入力に持つ要求を組み立てる。提供元に応答を保存させない（store: false）。
func newRequest(c Candidate) request {
	return request{
		Model: model,
		Input: []inputMessage{
			{Role: "developer", Content: instructions},
			{Role: "user", Content: `{"typed_after_in": ` + quote(c.WorkName) + `, "time_expression": ` + quote(c.Expression) + `}`},
		},
		Text:            textConfig{Format: textFormat{Type: "json_schema", Name: "leave_after", Strict: true, Schema: answerSchema}},
		Reasoning:       reasoning{Effort: reasoningEffort},
		Store:           false,
		MaxOutputTokens: maxOutputTokens,
	}
}

// quote は s を JSON の文字列にする。評価したときと同じ文字を送るため、`<` `>` `&` を `<` などに変えない。
func quote(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return `""` // string の変換は失敗しない
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// answer は AI の答え。minutes が nil のときは「退室までの時間ではない」。
type answer struct {
	minutes  *int
	workName string
}

type response struct {
	Status string `json:"status"`
	Output []struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
}

// parseResponse は応答から答えを取り出す。error には応答の中身を含めない。
func parseResponse(body []byte) (answer, error) {
	var resp response
	if err := json.Unmarshal(body, &resp); err != nil {
		return answer{}, errInvalidAnswer
	}
	if resp.Status != "completed" {
		return answer{}, errIncomplete
	}
	var text strings.Builder
	for _, item := range resp.Output {
		for _, content := range item.Content {
			switch content.Type {
			case "output_text":
				text.WriteString(content.Text)
			case "refusal":
				return answer{}, fmt.Errorf("%w: refusal", errInvalidAnswer)
			}
		}
	}
	return parseAnswer(text.String())
}

func parseAnswer(text string) (answer, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &fields); err != nil || len(fields) != 2 {
		return answer{}, errInvalidAnswer
	}
	var a answer
	var workName *string
	minutes, hasMinutes := fields["leave_after_minutes"]
	if !hasMinutes || json.Unmarshal(minutes, &a.minutes) != nil {
		return answer{}, errInvalidAnswer
	}
	if json.Unmarshal(fields["work_name"], &workName) != nil || workName == nil {
		return answer{}, errInvalidAnswer
	}
	a.workName = *workName
	return a, nil
}
