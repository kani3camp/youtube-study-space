package hintjudge

import (
	"strings"
	"time"

	"app.modules/core/openaiapi"
)

// 環境変数名。
const (
	// EnvMode は動作モード（off / count）を選ぶ Bot の環境変数。未設定は off と同じ。
	EnvMode = "CHAT_HINT_JUDGE_MODE"
	// EnvAPIKey は count のときだけ読む OpenAI の API キー。
	EnvAPIKey = openaiapi.EnvAPIKey
)

// Mode は判定の動作モード。返信するモードは存在しない。
type Mode string

const (
	// ModeOff は何も送らない（既定）。
	ModeOff Mode = "off"
	// ModeCount は判定だけを行い、結果を件数として数える。チャットへは何も返さない。
	ModeCount Mode = "count"
)

// Issue は、環境変数の設定に問題があり判定を無効にしたことを表す。
type Issue string

const (
	// IssueNone は問題がないこと。
	IssueNone Issue = ""
	// IssueInvalidMode は EnvMode が off / count 以外の値だったこと。
	IssueInvalidMode Issue = "invalid_mode"
	// IssueMissingAPIKey は count なのに API キーがなかったこと。
	IssueMissingAPIKey Issue = "missing_api_key"
)

// 既定値。
const (
	defaultWorkers          = 2
	defaultQueueSize        = 32
	defaultRequestTimeout   = 1500 * time.Millisecond
	defaultHourlyCallLimit  = 600
	defaultFailureThreshold = 5
	defaultPauseDuration    = 10 * time.Minute
)

// ModeFromEnv は環境変数から動作モードと API キーを読む。
// 値が不正、または count なのに API キーがない場合は ModeOff と Issue を返す。API キーは off のときは読まない。
func ModeFromEnv(getenv func(string) string) (mode Mode, apiKey string, issue Issue) {
	switch Mode(strings.ToLower(strings.TrimSpace(getenv(EnvMode)))) {
	case "", ModeOff:
		return ModeOff, "", IssueNone
	case ModeCount:
		apiKey = strings.TrimSpace(getenv(EnvAPIKey))
		if apiKey == "" {
			return ModeOff, "", IssueMissingAPIKey
		}
		return ModeCount, apiKey, IssueNone
	default:
		return ModeOff, "", IssueInvalidMode
	}
}
