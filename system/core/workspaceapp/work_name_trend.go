package workspaceapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"unicode"
	"unicode/utf8"

	"cloud.google.com/go/firestore"
	"github.com/openai/openai-go/v2" // imported as openai
	"github.com/openai/openai-go/v2/option"
	"github.com/openai/openai-go/v2/responses"
	"github.com/openai/openai-go/v2/shared"

	"app.modules/core/repository"
	"app.modules/core/utils"
	"app.modules/internal/logging"
)

const (
	maxWorkNameTrendRankings = 5
	minWorkNameTrendRank     = 1
	maxWorkNameTrendRank     = 5
	minWorkNameTrendCount    = 1
	minWorkNameTrendExamples = 1
	maxWorkNameTrendExamples = 5
)

// WorkNameTrendFailureReason は作業トレンドAI応答の検証失敗種別を表す。
type WorkNameTrendFailureReason string

const (
	WorkNameTrendFailureNilResponse          WorkNameTrendFailureReason = "nil_response"
	WorkNameTrendFailureIncomplete           WorkNameTrendFailureReason = "incomplete"
	WorkNameTrendFailureUnexpectedStatus     WorkNameTrendFailureReason = "unexpected_status"
	WorkNameTrendFailureResponseError        WorkNameTrendFailureReason = "response_error"
	WorkNameTrendFailureRefusal              WorkNameTrendFailureReason = "refusal"
	WorkNameTrendFailureUnexpectedOutputType WorkNameTrendFailureReason = "unexpected_output_type"
	WorkNameTrendFailureUnexpectedContent    WorkNameTrendFailureReason = "unexpected_content_type"
	WorkNameTrendFailureMissingOutputText    WorkNameTrendFailureReason = "missing_output_text"
	WorkNameTrendFailureEmptyOutputText      WorkNameTrendFailureReason = "empty_output_text"
	WorkNameTrendFailureInvalidJSON          WorkNameTrendFailureReason = "invalid_json"
	WorkNameTrendFailureSchemaMismatch       WorkNameTrendFailureReason = "schema_mismatch"
)

// WorkNameTrendResponseError は作業トレンドAI応答の検証失敗を表す。
// Error() には生応答や作業名を含めず、固定の分類情報だけを返す。
type WorkNameTrendResponseError struct {
	FailureReason     WorkNameTrendFailureReason
	ValidationCode    string
	ResponseID        string
	ResponseStatus    string
	IncompleteReason  string
	ResponseErrorCode string
	Cause             error
}

func (e *WorkNameTrendResponseError) Error() string {
	if e.ValidationCode != "" {
		return fmt.Sprintf("work name trend response invalid: %s (%s)", e.FailureReason, e.ValidationCode)
	}
	return fmt.Sprintf("work name trend response invalid: %s", e.FailureReason)
}

func (e *WorkNameTrendResponseError) Unwrap() error {
	return e.Cause
}

// LogAttrs はログ出力しても安全な構造化診断属性を返す。
func (e *WorkNameTrendResponseError) LogAttrs() []any {
	attrs := []any{
		slog.String("failure_reason", string(e.FailureReason)),
	}
	if e.ValidationCode != "" {
		attrs = append(attrs, slog.String("validation_code", e.ValidationCode))
	}
	if id := sanitizeWorkNameTrendLogToken(e.ResponseID, 128); id != "" {
		attrs = append(attrs, slog.String("response_id", id))
	}
	if st := sanitizeWorkNameTrendLogToken(e.ResponseStatus, 64); st != "" {
		attrs = append(attrs, slog.String("response_status", st))
	}
	if reason := sanitizeWorkNameTrendLogToken(e.IncompleteReason, 64); reason != "" {
		attrs = append(attrs, slog.String("incomplete_reason", reason))
	}
	if code := sanitizeWorkNameTrendLogToken(e.ResponseErrorCode, 64); code != "" {
		attrs = append(attrs, slog.String("response_error_code", code))
	}
	return attrs
}

// sanitizeWorkNameTrendLogToken は ID や列挙値らしい短い識別子だけを通し、自由文の混入を防ぐ。
func sanitizeWorkNameTrendLogToken(s string, maxLen int) string {
	if s == "" || len(s) > maxLen {
		return ""
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
		default:
			return ""
		}
	}
	return s
}

func (app *WorkspaceApp) UpdateWorkNameTrend(ctx context.Context, apiKey string) error {
	slog.Info(utils.NameOf(app.UpdateWorkNameTrend))

	workNames, err := app.readActiveWorkNames(ctx)
	if err != nil {
		return err
	}

	rankings, err := app.generateWorkNameTrendRankings(ctx, apiKey, workNames)
	if err != nil {
		return err
	}

	if err := app.saveWorkNameTrend(ctx, rankings); err != nil {
		return err
	}

	slog.Info(utils.NameOf(app.UpdateWorkNameTrend) + " finished")

	return nil
}

func (app *WorkspaceApp) readActiveWorkNames(ctx context.Context) ([]string, error) {
	var workNames []string
	memberSeats, err := app.Repository.ReadActiveWorkNameSeats(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("in ReadActiveWorkNameSeats(member seats): %w", err)
	}
	generalSeats, err := app.Repository.ReadActiveWorkNameSeats(ctx, false)
	if err != nil {
		return nil, fmt.Errorf("in ReadActiveWorkNameSeats(general seats): %w", err)
	}

	for _, seat := range memberSeats {
		workNames = append(workNames, seat.WorkName)
	}
	for _, seat := range generalSeats {
		workNames = append(workNames, seat.WorkName)
	}

	return workNames, nil
}

func (app *WorkspaceApp) generateWorkNameTrendRankings(ctx context.Context, apiKey string, workNames []string) ([]repository.WorkNameTrendRanking, error) {
	if len(workNames) == 0 {
		return []repository.WorkNameTrendRanking{}, nil
	}

	opts := []option.RequestOption{option.WithAPIKey(apiKey)}
	if app.workNameTrendOpenAIBaseURL != "" {
		opts = append(opts, option.WithBaseURL(app.workNameTrendOpenAIBaseURL))
	}
	client := openai.NewClient(opts...)
	return generateWorkNameTrendRankingsWithClient(ctx, client, workNames)
}

func generateWorkNameTrendRankingsWithClient(ctx context.Context, client openai.Client, workNames []string) ([]repository.WorkNameTrendRanking, error) {
	userInput := strings.Join(workNames, "\n")
	slog.InfoContext(ctx, "work name trend request started", "work_name_count", len(workNames))

	resp, err := client.Responses.New(ctx, newWorkNameTrendResponseParams(userInput))
	if err != nil {
		slog.WarnContext(ctx, "work name trend request failed", logging.ErrorClassAttrs("provider_request_failed", err)...)
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("work name trend provider request: %w", context.DeadlineExceeded)
		}
		if errors.Is(err, context.Canceled) {
			return nil, fmt.Errorf("work name trend provider request: %w", context.Canceled)
		}
		// 本文やURLを含み得る元エラーのメッセージは返さず、errors.Is/Asのために原因だけ保持する。
		return nil, &logging.ClassifiedError{Message: "work name trend provider request failed", Cause: err}
	}

	rankings, respErr := extractAndParseWorkNameTrendRankings(resp)
	if respErr != nil {
		attrs := append([]any{slog.String("error_class", "invalid_response")}, respErr.LogAttrs()...)
		slog.WarnContext(ctx, "work name trend response rejected", attrs...)
		return nil, respErr
	}
	slog.InfoContext(ctx, "work name trend rankings parsed", "ranking_count", len(rankings))

	return rankings, nil
}

func extractAndParseWorkNameTrendRankings(resp *responses.Response) ([]repository.WorkNameTrendRanking, *WorkNameTrendResponseError) {
	outputText, respErr := extractWorkNameTrendOutputText(resp)
	if respErr != nil {
		return nil, respErr
	}

	rankings, err := parseWorkNameTrendRankings(outputText)
	if err != nil {
		var trendErr *WorkNameTrendResponseError
		if errors.As(err, &trendErr) {
			return nil, attachResponseMetadata(trendErr, resp)
		}
		return nil, newWorkNameTrendResponseError(resp, WorkNameTrendFailureInvalidJSON, "", err)
	}
	return rankings, nil
}

func extractWorkNameTrendOutputText(resp *responses.Response) (string, *WorkNameTrendResponseError) {
	if resp == nil {
		return "", &WorkNameTrendResponseError{
			FailureReason: WorkNameTrendFailureNilResponse,
		}
	}

	switch resp.Status {
	case responses.ResponseStatusCompleted:
		// 正常完了のみ本文抽出へ進む。
	case responses.ResponseStatusIncomplete:
		return "", newWorkNameTrendResponseError(resp, WorkNameTrendFailureIncomplete, "", nil)
	default:
		return "", newWorkNameTrendResponseError(resp, WorkNameTrendFailureUnexpectedStatus, "", nil)
	}

	if resp.Error.Code != "" || resp.Error.Message != "" {
		return "", newWorkNameTrendResponseError(resp, WorkNameTrendFailureResponseError, "", nil)
	}

	var outputText strings.Builder
	hasOutputText := false

	for _, item := range resp.Output {
		switch item.Type {
		case "reasoning":
			// Reasoning モデルが付与する推論アイテムはスキップする。
			continue
		case "message":
			if item.Status != "" && item.Status != string(responses.ResponseOutputMessageStatusCompleted) {
				if item.Status == string(responses.ResponseOutputMessageStatusIncomplete) {
					return "", newWorkNameTrendResponseError(resp, WorkNameTrendFailureIncomplete, "message_incomplete", nil)
				}
				return "", newWorkNameTrendResponseError(resp, WorkNameTrendFailureUnexpectedStatus, "message_status", nil)
			}
			for _, content := range item.Content {
				switch content.Type {
				case "refusal":
					return "", newWorkNameTrendResponseError(resp, WorkNameTrendFailureRefusal, "", nil)
				case "output_text":
					hasOutputText = true
					outputText.WriteString(content.Text)
				default:
					return "", newWorkNameTrendResponseError(resp, WorkNameTrendFailureUnexpectedContent, "", nil)
				}
			}
		default:
			return "", newWorkNameTrendResponseError(resp, WorkNameTrendFailureUnexpectedOutputType, "", nil)
		}
	}

	if !hasOutputText {
		return "", newWorkNameTrendResponseError(resp, WorkNameTrendFailureMissingOutputText, "", nil)
	}
	text := outputText.String()
	if strings.TrimSpace(text) == "" {
		return "", newWorkNameTrendResponseError(resp, WorkNameTrendFailureEmptyOutputText, "", nil)
	}
	return text, nil
}

func newWorkNameTrendResponseError(
	resp *responses.Response,
	reason WorkNameTrendFailureReason,
	validationCode string,
	cause error,
) *WorkNameTrendResponseError {
	return attachResponseMetadata(&WorkNameTrendResponseError{
		FailureReason:  reason,
		ValidationCode: validationCode,
		Cause:          cause,
	}, resp)
}

func attachResponseMetadata(err *WorkNameTrendResponseError, resp *responses.Response) *WorkNameTrendResponseError {
	if resp == nil {
		return err
	}
	err.ResponseID = resp.ID
	err.ResponseStatus = string(resp.Status)
	err.IncompleteReason = resp.IncompleteDetails.Reason
	err.ResponseErrorCode = string(resp.Error.Code)
	return err
}

func newWorkNameTrendResponseParams(userInput string) responses.ResponseNewParams {
	return responses.ResponseNewParams{
		Model: shared.ResponsesModel("gpt-5.6-luna"),
		Reasoning: shared.ReasoningParam{
			Effort:  shared.ReasoningEffortMedium,
			Summary: shared.ReasoningSummaryAuto,
		},
		// 集計には保存が不要なため、省略時は保存される API 既定を避けて false を明示する。
		Store: openai.Bool(false),
		Instructions: openai.String(`作業内容の一覧を改行区切りで入力します。
作業内容のトレンドのジャンルをランキング形式で上位5個を列挙してください。
ランキングの各項目には、ジャンル名（genre）と、代表的な作業項目（examples）を別々に入れてください。
genre は「語学」「プログラミング」のような短い分類名だけにしてください。「（例：英単語、TOEIC）」のような例やかっこ書きは genre に付けず、作業項目は examples にだけ入れてください。
ただし、トレンドになっているとは言い難いものは、無理にランキングする必要はありません。
絵文字だけの作業内容もありますが、絵文字から意味を推測してください。
その他、作業内容の意味がわかりづらいものは集計では無視してください。
`),
		Input: responses.ResponseNewParamsInputUnion{
			OfString: openai.String(userInput),
		},
		Text: responses.ResponseTextConfigParam{
			Format: responses.ResponseFormatTextConfigUnionParam{
				OfJSONSchema: &responses.ResponseFormatTextJSONSchemaConfigParam{
					Name: "ranking_top5",
					Schema: map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"rankings": map[string]interface{}{
								"type":        "array",
								"description": "ランキングのリスト（最大５件）",
								"items": map[string]interface{}{
									"type": "object",
									"properties": map[string]interface{}{
										"rank": map[string]interface{}{
											"type":        "integer",
											"description": "順位（1〜5）",
											"minimum":     1,
											"maximum":     5,
										},
										"genre": map[string]interface{}{
											"type":        "string",
											"description": "ジャンル名。短い分類名だけを入れる。作業項目の例やかっこ書き（例：…）は含めず、例は examples に入れる",
										},
										"count": map[string]interface{}{
											"type":        "integer",
											"description": "対象作業項目のカウント数",
											"minimum":     1,
										},
										"examples": map[string]interface{}{
											"type":        "array",
											"description": "代表的な作業項目の例。ジャンル名には含めず、ここにだけ入れる",
											"minItems":    1,
											"maxItems":    5,
											"items": map[string]interface{}{
												"type":        "string",
												"description": "作業項目名",
											},
										},
									},
									"required":             []string{"rank", "genre", "count", "examples"},
									"additionalProperties": false,
								},
								"minItems": 0,
								"maxItems": 5,
							},
						},
						"required":             []string{"rankings"},
						"additionalProperties": false,
					},
					Strict: openai.Bool(true),
				},
			},
			Verbosity: responses.ResponseTextConfigVerbosityMedium,
		},
	}
}

type rawWorkNameTrendResponse struct {
	Rankings *[]*rawWorkNameTrendRanking `json:"rankings"`
}

type rawWorkNameTrendRanking struct {
	Rank     *int       `json:"rank"`
	Genre    *string    `json:"genre"`
	Count    *int       `json:"count"`
	Examples *[]*string `json:"examples"`
}

func parseWorkNameTrendRankings(outputText string) ([]repository.WorkNameTrendRanking, error) {
	if strings.TrimSpace(outputText) == "" {
		return nil, &WorkNameTrendResponseError{
			FailureReason: WorkNameTrendFailureEmptyOutputText,
		}
	}

	decoder := json.NewDecoder(strings.NewReader(outputText))
	decoder.DisallowUnknownFields()

	var raw *rawWorkNameTrendResponse
	if err := decoder.Decode(&raw); err != nil {
		return nil, classifyWorkNameTrendDecodeError(err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, &WorkNameTrendResponseError{
			FailureReason:  WorkNameTrendFailureInvalidJSON,
			ValidationCode: "trailing_tokens",
			Cause:          err,
		}
	}

	if raw == nil {
		return nil, &WorkNameTrendResponseError{
			FailureReason:  WorkNameTrendFailureSchemaMismatch,
			ValidationCode: "root_null",
		}
	}
	if raw.Rankings == nil {
		return nil, &WorkNameTrendResponseError{
			FailureReason:  WorkNameTrendFailureSchemaMismatch,
			ValidationCode: "rankings_missing_or_null",
		}
	}

	rawRankings := *raw.Rankings
	if len(rawRankings) > maxWorkNameTrendRankings {
		return nil, &WorkNameTrendResponseError{
			FailureReason:  WorkNameTrendFailureSchemaMismatch,
			ValidationCode: "rankings_too_many",
		}
	}

	rankings := make([]repository.WorkNameTrendRanking, 0, len(rawRankings))
	for i, item := range rawRankings {
		if item == nil {
			return nil, &WorkNameTrendResponseError{
				FailureReason:  WorkNameTrendFailureSchemaMismatch,
				ValidationCode: "ranking_item_null",
			}
		}
		if item.Rank == nil {
			return nil, &WorkNameTrendResponseError{
				FailureReason:  WorkNameTrendFailureSchemaMismatch,
				ValidationCode: "rank_missing_or_null",
			}
		}
		rank := *item.Rank
		if rank < minWorkNameTrendRank || rank > maxWorkNameTrendRank {
			return nil, &WorkNameTrendResponseError{
				FailureReason:  WorkNameTrendFailureSchemaMismatch,
				ValidationCode: "rank_out_of_range",
			}
		}
		if rank != i+1 {
			return nil, &WorkNameTrendResponseError{
				FailureReason:  WorkNameTrendFailureSchemaMismatch,
				ValidationCode: "rank_invalid_sequence",
			}
		}
		if item.Genre == nil {
			return nil, &WorkNameTrendResponseError{
				FailureReason:  WorkNameTrendFailureSchemaMismatch,
				ValidationCode: "genre_missing_or_null",
			}
		}
		if strings.TrimSpace(*item.Genre) == "" {
			return nil, &WorkNameTrendResponseError{
				FailureReason:  WorkNameTrendFailureSchemaMismatch,
				ValidationCode: "genre_empty",
			}
		}
		if item.Count == nil {
			return nil, &WorkNameTrendResponseError{
				FailureReason:  WorkNameTrendFailureSchemaMismatch,
				ValidationCode: "count_missing_or_null",
			}
		}
		if *item.Count < minWorkNameTrendCount {
			return nil, &WorkNameTrendResponseError{
				FailureReason:  WorkNameTrendFailureSchemaMismatch,
				ValidationCode: "count_out_of_range",
			}
		}
		if item.Examples == nil {
			return nil, &WorkNameTrendResponseError{
				FailureReason:  WorkNameTrendFailureSchemaMismatch,
				ValidationCode: "examples_missing_or_null",
			}
		}
		rawExamples := *item.Examples
		if len(rawExamples) < minWorkNameTrendExamples || len(rawExamples) > maxWorkNameTrendExamples {
			return nil, &WorkNameTrendResponseError{
				FailureReason:  WorkNameTrendFailureSchemaMismatch,
				ValidationCode: "examples_length_out_of_range",
			}
		}
		examples := make([]string, 0, len(rawExamples))
		for _, example := range rawExamples {
			if example == nil {
				return nil, &WorkNameTrendResponseError{
					FailureReason:  WorkNameTrendFailureSchemaMismatch,
					ValidationCode: "example_null",
				}
			}
			if strings.TrimSpace(*example) == "" {
				return nil, &WorkNameTrendResponseError{
					FailureReason:  WorkNameTrendFailureSchemaMismatch,
					ValidationCode: "example_empty",
				}
			}
			examples = append(examples, *example)
		}

		genre := *item.Genre
		// ジャンル名が例のかっこだけで、外すと空になる場合は、外す前の名前で保存する。
		// 応答全体を捨てると、画面が古いトレンドのまま止まる害のほうが大きいため。
		if stripped := stripTrailingExampleParentheticals(genre); stripped != "" {
			genre = stripped
		}

		rankings = append(rankings, repository.WorkNameTrendRanking{
			Rank:     rank,
			Genre:    genre,
			Count:    *item.Count,
			Examples: examples,
		})
	}

	return rankings, nil
}

func classifyWorkNameTrendDecodeError(err error) *WorkNameTrendResponseError {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return &WorkNameTrendResponseError{
			FailureReason:  WorkNameTrendFailureSchemaMismatch,
			ValidationCode: "type_mismatch",
			Cause:          err,
		}
	}
	if strings.HasPrefix(err.Error(), "json: unknown field ") {
		return &WorkNameTrendResponseError{
			FailureReason:  WorkNameTrendFailureSchemaMismatch,
			ValidationCode: "unknown_field",
			Cause:          err,
		}
	}
	return &WorkNameTrendResponseError{
		FailureReason:  WorkNameTrendFailureInvalidJSON,
		ValidationCode: "syntax_error",
		Cause:          err,
	}
}

func (app *WorkspaceApp) saveWorkNameTrend(ctx context.Context, rankings []repository.WorkNameTrendRanking) error {
	// DBに保存
	workNameTrend := repository.WorkNameTrendDoc{
		Ranking:  normalizeWorkNameTrendRankings(rankings),
		RankedAt: app.currentTime(),
	}
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		return app.Repository.UpdateWorkNameTrend(ctx, tx, workNameTrend)
	})
	if txErr != nil {
		return fmt.Errorf("in app.RunTransaction(): %w", txErr)
	}

	return nil
}

func normalizeWorkNameTrendRankings(rankings []repository.WorkNameTrendRanking) []repository.WorkNameTrendRanking {
	if rankings == nil {
		return []repository.WorkNameTrendRanking{}
	}
	return rankings
}

// stripTrailingExampleParentheticals は、ジャンル名の末尾に付いた「例を示すかっこ書き」だけを取り除く。
// 例は examples に別で保存されるため、ジャンル名に重ねて持たない（AI が指示を守らなかった場合の保険）。
//
// 誤って名前を削るほうが例が残るより害が大きいため、取り除くのは印がはっきりしたものだけにする。
// 全角・半角どちらのかっこでも、かっこ内が次のいずれかで始まるものを外す。
//   - 「例」の直後に全角・半角のコロンか空白が続く、または「例」だけ（「（例：英単語）」「（例 英単語）」「（例）」）
//   - 「例えば」「たとえば」
//   - 「e.g.」「for example」（大文字小文字・全角ピリオド「e．g．」は区別しない）。ただし直後に区切り（空白・コロン・カンマ）と
//     中身が続くときだけ。「（e.g.）」のように印だけのものは残す
//
// 「eg」「EG」のような略語は、「ガンプラ（EG）」のように名前そのものでもあり得るため、印とみなさない。
//
// 「C++（競プロ）」「Java（例外処理・ログ設計）」のような名前そのもののかっこ書きは残す。
// 取り除いた結果が空になる場合は空文字を返す。呼び出し側が元の名前へ戻す。
func stripTrailingExampleParentheticals(genre string) string {
	s := strings.TrimSpace(genre)
	for {
		open, ok := trailingParenthesisStart(s)
		if !ok {
			return s
		}
		inner := s[open:]
		// inner は「(…)」全体。先頭と末尾の1文字（かっこ）を除く。
		_, openSize := utf8.DecodeRuneInString(inner)
		_, closeSize := utf8.DecodeLastRuneInString(inner)
		if !isExampleMarkerContent(inner[openSize : len(inner)-closeSize]) {
			return s
		}
		s = strings.TrimSpace(s[:open])
	}
}

// trailingParenthesisStart は、末尾が閉じかっこのとき、対応する開きかっこのバイト位置を返す。
// 全角・半角のかっこは同じ種類として数え、入れ子にも対応する。対応が取れない場合は false を返す。
func trailingParenthesisStart(s string) (int, bool) {
	last, _ := utf8.DecodeLastRuneInString(s)
	if last != ')' && last != '）' {
		return 0, false
	}
	depth := 0
	for i := len(s); i > 0; {
		r, size := utf8.DecodeLastRuneInString(s[:i])
		i -= size
		switch r {
		case ')', '）':
			depth++
		case '(', '（':
			depth--
			if depth == 0 {
				return i, true
			}
		}
	}
	return 0, false
}

// isExampleMarkerContent は、かっこの中身が「例の印」で始まるかを返す。
func isExampleMarkerContent(inner string) bool {
	inner = strings.TrimSpace(inner)

	// 全角ピリオドは半角へそろえて比べる。
	lower := strings.ToLower(strings.ReplaceAll(inner, "．", "."))
	for _, marker := range []string{"e.g.", "for example"} {
		if rest, ok := strings.CutPrefix(lower, marker); ok && isDelimitedExampleContent(rest) {
			return true
		}
	}

	// 「例えば」は名前そのものの語としてかっこの先頭に来ることがないため、区切りなしでも印とみなす。
	if strings.HasPrefix(inner, "例えば") || strings.HasPrefix(inner, "たとえば") {
		return true
	}
	// 「例」は「例外」「例題」などの語の先頭でもあるため、直後が区切りのときだけ印とみなす。
	if rest, ok := strings.CutPrefix(inner, "例"); ok {
		return startsWithMarkerDelimiter(rest, ":：")
	}
	return false
}

// startsWithMarkerDelimiter は、rest が空か、先頭が空白または delimiters のいずれかかを返す。
func startsWithMarkerDelimiter(rest string, delimiters string) bool {
	if rest == "" {
		return true
	}
	next, _ := utf8.DecodeRuneInString(rest)
	return unicode.IsSpace(next) || strings.ContainsRune(delimiters, next)
}

// isDelimitedExampleContent は、英語の印の直後が「区切り（空白・コロン・カンマ）で始まり、そのあとに中身が続く」かを返す。
// 印だけのかっこや、印の直後に文字が続く語（"for examples" など）は例として扱わない。
func isDelimitedExampleContent(rest string) bool {
	next, _ := utf8.DecodeRuneInString(rest)
	if next == utf8.RuneError || (!unicode.IsSpace(next) && !strings.ContainsRune(":：,，、", next)) {
		return false
	}
	return strings.TrimLeftFunc(rest, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(":：,，、.．", r)
	}) != ""
}
