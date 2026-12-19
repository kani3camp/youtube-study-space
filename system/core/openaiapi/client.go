// Package openaiapi は、ライブチャットの内容を OpenAI の API へ送る機能が共通で守ることをまとめる。
//
//   - 送信先と認証情報は、呼び出し元が渡したものだけを使う。環境変数やリダイレクトでは変わらない。
//   - 遅い API を待って処理を滞らせないよう、自動では再試行しない。
//   - 失敗のログに、要求や応答の中身を含めない。
//   - URL・メールアドレス・長い数字などを含む文は送らない（ContainsSensitiveText）。
package openaiapi

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"

	"github.com/openai/openai-go/v2" // imported as openai
	"github.com/openai/openai-go/v2/option"
)

// EnvAPIKey は OpenAI の API キーを置く環境変数。読むのは、使う機能が有効なときだけにする。
const EnvAPIKey = "OPENAI_API_KEY"

// baseURL は公式の接続先。環境変数では変えられない。
const baseURL = "https://api.openai.com/v1/"

// errRedirectNotAllowed は、API がリダイレクトを返したことを表す。本文とキーを別の宛先へ送らないため、従わない。
var errRedirectNotAllowed = errors.New("redirect is not allowed")

// NewClient は client を作る。testBaseURL と httpClient はテストの差し替え用で、本番では空（nil）にする。
//
// openai.NewClient は OPENAI_BASE_URL・OPENAI_API_KEY・OPENAI_ORG_ID・OPENAI_PROJECT_ID・OPENAI_WEBHOOK_SECRET を
// 自動で読むため使わない。Options を直接指定し、環境変数で送信先や認証情報が変わらないようにする。
func NewClient(apiKey, testBaseURL string, httpClient option.HTTPClient) openai.Client {
	url := baseURL
	if testBaseURL != "" {
		url = testBaseURL
	}
	if httpClient == nil {
		httpClient = &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return errRedirectNotAllowed },
		}
	}
	return openai.Client{Options: []option.RequestOption{
		option.WithBaseURL(url),
		option.WithAPIKey(apiKey),
		option.WithMaxRetries(0),
		option.WithHTTPClient(httpClient),
	}}
}

// IsTimeout は、err が締め切りや通信の時間切れによるものかを返す。
func IsTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// FailureAttrs は失敗のログ属性。err のメッセージや、提供元のエラー本文の項目（送った内容を含み得る）は含めない。
func FailureAttrs(class string, err error) []any {
	attrs := []any{slog.String("error_class", class), slog.Bool("timeout", IsTimeout(err))}
	var apiErr *openai.Error
	if errors.As(err, &apiErr) {
		attrs = append(attrs, slog.Int("http_status", apiErr.StatusCode))
	}
	return attrs
}
