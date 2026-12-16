package hintjudge

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"

	"github.com/openai/openai-go/v2" // imported as openai
	"github.com/openai/openai-go/v2/option"

	"app.modules/internal/logging"
)

// apiBaseURL は Decisions API の公式の接続先。環境変数では変えられない。
const apiBaseURL = "https://api.openai.com/v1/"

// errRedirectNotAllowed は、API がリダイレクトを返したことを表す。本文とキーを別の宛先へ送らないため、従わない。
var errRedirectNotAllowed = errors.New("redirect is not allowed")

// decisionsClient は Decisions API（POST /v1/decisions）を呼ぶ。
//
// Decisions API には、Responses API の `store` に当たる要求パラメータがない。
// `/v1/decisions` は提供元がアプリケーションの状態として何も保持しない仕様で、不正利用の監視用ログだけが
// 既定で最長 30 日残る（https://developers.openai.com/api/docs/guides/your-data）。
// そのため、保存を抑える設定は送らない。利用者を特定できる `safety_identifier` も送らない。
//
// 公式 SDK の Decisions 用の型は v3 にしかないため、依存は増やさず、v2 の汎用リクエストで呼ぶ。
//   - openai.NewClient は OPENAI_BASE_URL・OPENAI_API_KEY・OPENAI_ORG_ID・OPENAI_PROJECT_ID・
//     OPENAI_WEBHOOK_SECRET を自動で読むため使わない。Options を直接指定し、環境変数で送信先や認証情報が
//     変わらないようにする。
//   - SDK の自動再試行は、遅い API を待って処理を滞らせないよう無効にする。
//   - リダイレクトには従わない。
type decisionsClient struct {
	client openai.Client
}

// newDecisionsClient は client を作る。baseURL と httpClient はテストの差し替え用で、本番では空（nil）にする。
func newDecisionsClient(apiKey, baseURL string, httpClient option.HTTPClient) decisionsClient {
	if baseURL == "" {
		baseURL = apiBaseURL
	}
	if httpClient == nil {
		httpClient = &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return errRedirectNotAllowed },
		}
	}
	return decisionsClient{client: openai.Client{Options: []option.RequestOption{
		option.WithBaseURL(baseURL),
		option.WithAPIKey(apiKey),
		option.WithMaxRetries(0),
		option.WithHTTPClient(httpClient),
	}}}
}

type decisionRequest struct {
	Model     string             `json:"model"`
	Input     []decisionMessage  `json:"input"`
	Questions []decisionQuestion `json:"questions"`
}

type decisionMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type decisionJSONPart struct {
	Type string         `json:"type"`
	Data map[string]any `json:"data"`
}

type decisionQuestion struct {
	Type         string `json:"type"`
	Name         string `json:"name"`
	Instructions string `json:"instructions"`
}

// newDecisionRequest は、発言の本文だけを入力に持つ要求を組み立てる。名前・ID など本文以外は含めない。
func newDecisionRequest(text string) decisionRequest {
	req := decisionRequest{
		Model: model,
		Input: []decisionMessage{
			{Role: "developer", Content: contextInstruction},
			{Role: "user", Content: []decisionJSONPart{{
				Type: "input_json",
				Data: map[string]any{"chat_message": text},
			}}},
		},
		Questions: make([]decisionQuestion, 0, len(questions)),
	}
	for _, q := range questions {
		req.Questions = append(req.Questions, decisionQuestion{Type: "predicate", Name: q.name, Instructions: q.instructions})
	}
	return req
}

type decisionResponse struct {
	Answers []decisionAnswer `json:"answers"`
}

type decisionAnswer struct {
	Type        string   `json:"type"`
	Name        string   `json:"name"`
	Probability *float64 `json:"probability"`
}

// decide は発言 1 件について質問ごとの確率を返す。再試行はしない。
// 返す map には、確率が付いた predicate の答えだけが入る。答えが揃っているかは呼び出し側が式の中で確かめる。
// 通信・HTTP・応答の形式の失敗は error で返す。この error のメッセージはログに出さない。
func (c decisionsClient) decide(ctx context.Context, text string) (map[string]float64, error) {
	var body []byte
	if err := c.client.Post(ctx, "decisions", newDecisionRequest(text), &body); err != nil {
		// 要求・応答の中身を含み得る元エラーのメッセージは返さず、errors.Is/As のために原因だけ保持する。
		return nil, &logging.ClassifiedError{Message: "decisions request failed", Cause: err}
	}
	return parseDecisionResponse(body)
}

func parseDecisionResponse(body []byte) (map[string]float64, error) {
	var resp decisionResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, &logging.ClassifiedError{Message: "decisions response is not valid json", Cause: errInvalidResponse}
	}

	probabilities := make(map[string]float64, len(questions))
	for _, answer := range resp.Answers {
		if answer.Type != "predicate" || answer.Probability == nil {
			continue
		}
		if _, dup := probabilities[answer.Name]; dup {
			// 同じ質問の答えが複数ある応答は信用せず、判定できないものとして扱う。
			probabilities[answer.Name] = math.NaN()
			continue
		}
		probabilities[answer.Name] = *answer.Probability
	}
	return probabilities, nil
}

// errInvalidResponse は、HTTP 200 で受け取った本文が JSON として読めなかったことを表す。
var errInvalidResponse = errors.New("invalid decisions response")
