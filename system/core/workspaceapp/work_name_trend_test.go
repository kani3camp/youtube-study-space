package workspaceapp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/openai/openai-go/v2"
	"github.com/openai/openai-go/v2/option"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"app.modules/core/repository"
	mock_myfirestore "app.modules/core/repository/mocks"
)

func completedMessagePayload(id string, outputText string) map[string]any {
	return map[string]any{
		"id":     id,
		"status": "completed",
		"output": []any{
			map[string]any{
				"type":   "message",
				"status": "completed",
				"content": []any{
					map[string]any{"type": "output_text", "text": outputText},
				},
			},
		},
	}
}

func TestGenerateWorkNameTrendRankingsDoesNotLogWorkNamesOrResponse(t *testing.T) {
	const workName = "PRIVATE_WORK_TITLE_481"
	const responseExample = "PRIVATE_MODEL_EXAMPLE_731"
	responseText := `{"rankings":[{"rank":1,"genre":"study","count":1,"examples":["` + responseExample + `"]}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request: %v", err)
		}
		if !bytes.Contains(body, []byte(workName)) {
			t.Error("expected synthetic work name in provider request")
		}
		var requestBody struct {
			Store *bool `json:"store"`
		}
		if err := json.Unmarshal(body, &requestBody); err != nil {
			t.Errorf("decode provider request: %v", err)
		}
		if requestBody.Store == nil {
			t.Error("expected store to be explicitly set in provider request")
		} else if *requestBody.Store {
			t.Error("expected store=false in provider request")
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(completedMessagePayload("resp_ok_1", responseText)); err != nil {
			t.Errorf("write provider response: %v", err)
		}
	}))
	defer server.Close()

	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	client := openai.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("synthetic-test-key"))
	rankings, err := generateWorkNameTrendRankingsWithClient(context.Background(), client, []string{workName})
	require.NoError(t, err)
	require.Len(t, rankings, 1)
	assert.Equal(t, responseExample, rankings[0].Examples[0])
	assert.Contains(t, logs.String(), `"work_name_count":1`)
	assert.Contains(t, logs.String(), `"ranking_count":1`)
	assert.NotContains(t, logs.String(), workName)
	assert.NotContains(t, logs.String(), responseExample)
	assert.NotContains(t, logs.String(), responseText)
}

func TestGenerateWorkNameTrendRankingsAcceptsReasoningWithMessage(t *testing.T) {
	responseText := `{"rankings":[{"rank":1,"genre":"study","count":3,"examples":["math","english"]}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"id":     "resp_reasoning_ok",
			"status": "completed",
			"output": []any{
				map[string]any{
					"type": "reasoning",
					"id":   "rs_1",
				},
				map[string]any{
					"type":   "message",
					"status": "completed",
					"content": []any{
						map[string]any{"type": "output_text", "text": responseText},
					},
				},
			},
		}); err != nil {
			t.Errorf("write provider response: %v", err)
		}
	}))
	defer server.Close()

	client := openai.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("synthetic-test-key"))
	rankings, err := generateWorkNameTrendRankingsWithClient(context.Background(), client, []string{"math"})
	require.NoError(t, err)
	assert.Equal(t, []repository.WorkNameTrendRanking{
		{Rank: 1, Genre: "study", Count: 3, Examples: []string{"math", "english"}},
	}, rankings)
}

func TestGenerateWorkNameTrendRankingsProviderErrorDoesNotLeakResponse(t *testing.T) {
	const workName = "PRIVATE_WORK_TITLE_482"
	const providerBody = "PRIVATE_PROVIDER_ERROR_BODY_732"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		if _, err := io.WriteString(w, `{"error":{"message":"`+providerBody+`","type":"invalid_request_error"}}`); err != nil {
			t.Errorf("write provider error: %v", err)
		}
	}))
	defer server.Close()

	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	client := openai.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("synthetic-test-key"))
	_, err := generateWorkNameTrendRankingsWithClient(context.Background(), client, []string{workName})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), providerBody)
	assert.Contains(t, logs.String(), `"error_class":"provider_request_failed"`)
	for _, secret := range []string{workName, providerBody, "synthetic-test-key"} {
		assert.False(t, strings.Contains(logs.String(), secret), "logs contain synthetic private value")
	}
}

func TestGenerateWorkNameTrendRankingsInvalidResponseDoesNotLogOutput(t *testing.T) {
	const privateOutput = "PRIVATE_INVALID_MODEL_OUTPUT_733"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(completedMessagePayload("resp_invalid_json_1", privateOutput)); err != nil {
			t.Errorf("write provider response: %v", err)
		}
	}))
	defer server.Close()

	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	client := openai.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("synthetic-test-key"))
	_, err := generateWorkNameTrendRankingsWithClient(context.Background(), client, []string{"PRIVATE_WORK_TITLE_483"})
	require.Error(t, err)
	var respErr *WorkNameTrendResponseError
	require.ErrorAs(t, err, &respErr)
	assert.Equal(t, WorkNameTrendFailureInvalidJSON, respErr.FailureReason)
	assert.Equal(t, "resp_invalid_json_1", respErr.ResponseID)
	assert.Equal(t, "completed", respErr.ResponseStatus)
	assert.NotContains(t, err.Error(), privateOutput)
	assert.Contains(t, logs.String(), `"error_class":"invalid_response"`)
	assert.Contains(t, logs.String(), `"failure_reason":"invalid_json"`)
	assert.Contains(t, logs.String(), `"response_id":"resp_invalid_json_1"`)
	assert.Contains(t, logs.String(), `"response_status":"completed"`)
	assert.NotContains(t, logs.String(), privateOutput)
	assert.NotContains(t, logs.String(), "PRIVATE_WORK_TITLE_483")
}

func TestGenerateWorkNameTrendRankingsRejectsAbnormalResponsesAPIStates(t *testing.T) {
	const privateText = "PRIVATE_AI_CONTENT_999"

	tests := []struct {
		name              string
		payload           map[string]any
		wantReason        WorkNameTrendFailureReason
		wantLogSubstrings []string
	}{
		{
			name: "incomplete max_output_tokens",
			payload: map[string]any{
				"id":                 "resp_inc_tokens",
				"status":             "incomplete",
				"incomplete_details": map[string]any{"reason": "max_output_tokens"},
				"output": []any{map[string]any{
					"type":    "message",
					"status":  "incomplete",
					"content": []any{map[string]any{"type": "output_text", "text": privateText}},
				}},
			},
			wantReason: WorkNameTrendFailureIncomplete,
			wantLogSubstrings: []string{
				`"error_class":"invalid_response"`,
				`"failure_reason":"incomplete"`,
				`"response_id":"resp_inc_tokens"`,
				`"response_status":"incomplete"`,
				`"incomplete_reason":"max_output_tokens"`,
			},
		},
		{
			name: "incomplete content_filter",
			payload: map[string]any{
				"id":                 "resp_inc_filter",
				"status":             "incomplete",
				"incomplete_details": map[string]any{"reason": "content_filter"},
				"output":             []any{},
			},
			wantReason: WorkNameTrendFailureIncomplete,
			wantLogSubstrings: []string{
				`"failure_reason":"incomplete"`,
				`"incomplete_reason":"content_filter"`,
			},
		},
		{
			name: "failed response status with error code",
			payload: map[string]any{
				"id":     "resp_failed_1",
				"status": "failed",
				"error":  map[string]any{"code": "server_error", "message": privateText},
				"output": []any{},
			},
			wantReason: WorkNameTrendFailureUnexpectedStatus,
			wantLogSubstrings: []string{
				`"failure_reason":"unexpected_status"`,
				`"response_id":"resp_failed_1"`,
				`"response_status":"failed"`,
				`"response_error_code":"server_error"`,
			},
		},
		{
			name: "in_progress status",
			payload: map[string]any{
				"id":     "resp_in_progress",
				"status": "in_progress",
				"output": []any{},
			},
			wantReason: WorkNameTrendFailureUnexpectedStatus,
			wantLogSubstrings: []string{
				`"failure_reason":"unexpected_status"`,
				`"response_status":"in_progress"`,
			},
		},
		{
			name: "missing status",
			payload: map[string]any{
				"id": "resp_no_status",
				"output": []any{map[string]any{
					"type":    "message",
					"content": []any{map[string]any{"type": "output_text", "text": `{"rankings":[]}`}},
				}},
			},
			wantReason: WorkNameTrendFailureUnexpectedStatus,
			wantLogSubstrings: []string{
				`"failure_reason":"unexpected_status"`,
				`"response_id":"resp_no_status"`,
			},
		},
		{
			name: "completed status but error object populated",
			payload: map[string]any{
				"id":     "resp_completed_err",
				"status": "completed",
				"error":  map[string]any{"code": "server_error", "message": privateText},
				"output": []any{map[string]any{
					"type":    "message",
					"content": []any{map[string]any{"type": "output_text", "text": `{"rankings":[]}`}},
				}},
			},
			wantReason: WorkNameTrendFailureResponseError,
			wantLogSubstrings: []string{
				`"failure_reason":"response_error"`,
				`"response_error_code":"server_error"`,
			},
		},
		{
			name: "message item status incomplete",
			payload: map[string]any{
				"id":     "resp_msg_incomplete",
				"status": "completed",
				"output": []any{map[string]any{
					"type":    "message",
					"status":  "incomplete",
					"content": []any{map[string]any{"type": "output_text", "text": `{"rankings":[]}`}},
				}},
			},
			wantReason: WorkNameTrendFailureIncomplete,
			wantLogSubstrings: []string{
				`"failure_reason":"incomplete"`,
				`"validation_code":"message_incomplete"`,
			},
		},
		{
			name: "refusal content only",
			payload: map[string]any{
				"id":     "resp_refusal_1",
				"status": "completed",
				"output": []any{map[string]any{
					"type":    "message",
					"status":  "completed",
					"content": []any{map[string]any{"type": "refusal", "refusal": privateText}},
				}},
			},
			wantReason: WorkNameTrendFailureRefusal,
			wantLogSubstrings: []string{
				`"failure_reason":"refusal"`,
				`"response_id":"resp_refusal_1"`,
			},
		},
		{
			name: "refusal mixed with output_text",
			payload: map[string]any{
				"id":     "resp_refusal_mixed",
				"status": "completed",
				"output": []any{map[string]any{
					"type":   "message",
					"status": "completed",
					"content": []any{
						map[string]any{"type": "output_text", "text": `{"rankings":[]}`},
						map[string]any{"type": "refusal", "refusal": privateText},
					},
				}},
			},
			wantReason: WorkNameTrendFailureRefusal,
			wantLogSubstrings: []string{
				`"failure_reason":"refusal"`,
			},
		},
		{
			name: "no output items",
			payload: map[string]any{
				"id":     "resp_no_output",
				"status": "completed",
				"output": []any{},
			},
			wantReason: WorkNameTrendFailureMissingOutputText,
			wantLogSubstrings: []string{
				`"failure_reason":"missing_output_text"`,
			},
		},
		{
			name: "reasoning item only without message",
			payload: map[string]any{
				"id":     "resp_reasoning_only",
				"status": "completed",
				"output": []any{map[string]any{"type": "reasoning", "id": "rs_1"}},
			},
			wantReason: WorkNameTrendFailureMissingOutputText,
			wantLogSubstrings: []string{
				`"failure_reason":"missing_output_text"`,
			},
		},
		{
			name: "unexpected output item type",
			payload: map[string]any{
				"id":     "resp_tool_call",
				"status": "completed",
				"output": []any{map[string]any{"type": "function_call", "name": privateText}},
			},
			wantReason: WorkNameTrendFailureUnexpectedOutputType,
			wantLogSubstrings: []string{
				`"failure_reason":"unexpected_output_type"`,
			},
		},
		{
			name: "unexpected message content type",
			payload: map[string]any{
				"id":     "resp_bad_content_type",
				"status": "completed",
				"output": []any{map[string]any{
					"type":    "message",
					"status":  "completed",
					"content": []any{map[string]any{"type": "audio", "text": privateText}},
				}},
			},
			wantReason: WorkNameTrendFailureUnexpectedContent,
			wantLogSubstrings: []string{
				`"failure_reason":"unexpected_content_type"`,
			},
		},
		{
			name: "empty output text",
			payload: map[string]any{
				"id":     "resp_empty_text",
				"status": "completed",
				"output": []any{map[string]any{
					"type":    "message",
					"status":  "completed",
					"content": []any{map[string]any{"type": "output_text", "text": "   \n\t "}},
				}},
			},
			wantReason: WorkNameTrendFailureEmptyOutputText,
			wantLogSubstrings: []string{
				`"failure_reason":"empty_output_text"`,
			},
		},
		{
			name: "unknown field does not leak field name",
			payload: completedMessagePayload(
				"resp_unknown_field",
				`{"rankings":[],"`+privateText+`":1}`,
			),
			wantReason: WorkNameTrendFailureSchemaMismatch,
			wantLogSubstrings: []string{
				`"failure_reason":"schema_mismatch"`,
				`"validation_code":"unknown_field"`,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(tc.payload); err != nil {
					t.Errorf("write provider response: %v", err)
				}
			}))
			defer server.Close()

			var logs bytes.Buffer
			previousLogger := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previousLogger) })

			client := openai.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("synthetic-test-key"))
			rankings, err := generateWorkNameTrendRankingsWithClient(context.Background(), client, []string{"PRIVATE_WORK_999"})
			require.Error(t, err)
			assert.Nil(t, rankings)

			var respErr *WorkNameTrendResponseError
			require.ErrorAs(t, err, &respErr)
			assert.Equal(t, tc.wantReason, respErr.FailureReason)

			for _, want := range tc.wantLogSubstrings {
				assert.Contains(t, logs.String(), want)
			}
			assert.NotContains(t, logs.String(), privateText)
			assert.NotContains(t, err.Error(), privateText)
			assert.NotContains(t, logs.String(), "PRIVATE_WORK_999")
		})
	}
}

func TestUpdateWorkNameTrend_EmptyWorkNames(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	ctx := context.Background()
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)
	mockDB := mock_myfirestore.NewMockRepository(ctrl)
	mockFirestoreClient := mock_myfirestore.NewMockDBClient(ctrl)

	mockDB.EXPECT().ReadActiveWorkNameSeats(gomock.Any(), true).Return([]repository.SeatDoc{}, nil).Times(1)
	mockDB.EXPECT().ReadActiveWorkNameSeats(gomock.Any(), false).Return([]repository.SeatDoc{}, nil).Times(1)
	mockDB.EXPECT().FirestoreClient().Return(mockFirestoreClient).Times(1)

	var savedWorkNameTrend *repository.WorkNameTrendDoc
	mockDB.EXPECT().UpdateWorkNameTrend(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, tx *firestore.Transaction, workNameTrend repository.WorkNameTrendDoc) error {
			savedWorkNameTrend = &workNameTrend
			return nil
		}).
		Times(1)
	mockFirestoreClient.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, opts ...firestore.TransactionOption) error {
			tx := &firestore.Transaction{}
			return f(ctx, tx)
		}).
		Times(1)

	app := WorkspaceApp{
		Repository: mockDB,
		nowFunc:    func() time.Time { return fixedNow },
	}

	err := app.UpdateWorkNameTrend(ctx, "dummy-api-key")

	require.NoError(t, err)
	require.NotNil(t, savedWorkNameTrend)
	assert.NotNil(t, savedWorkNameTrend.Ranking)
	assert.Empty(t, savedWorkNameTrend.Ranking)
	assert.Equal(t, fixedNow, savedWorkNameTrend.RankedAt)
}

func TestUpdateWorkNameTrend_SavesValidResponseToFirestore(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(completedMessagePayload(
			"resp_valid_save",
			`{"rankings":[{"rank":1,"genre":"語学","count":2,"examples":["英単語","リスニング"]}]}`,
		)); err != nil {
			t.Errorf("write provider response: %v", err)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	fixedNow := time.Date(2026, time.May, 10, 12, 0, 0, 0, time.UTC)
	mockDB := mock_myfirestore.NewMockRepository(ctrl)
	mockFirestoreClient := mock_myfirestore.NewMockDBClient(ctrl)

	mockDB.EXPECT().ReadActiveWorkNameSeats(gomock.Any(), true).Return([]repository.SeatDoc{{WorkName: "英単語"}}, nil).Times(1)
	mockDB.EXPECT().ReadActiveWorkNameSeats(gomock.Any(), false).Return([]repository.SeatDoc{{WorkName: "リスニング"}}, nil).Times(1)
	mockDB.EXPECT().FirestoreClient().Return(mockFirestoreClient).Times(1)

	var saved *repository.WorkNameTrendDoc
	mockDB.EXPECT().UpdateWorkNameTrend(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, tx *firestore.Transaction, doc repository.WorkNameTrendDoc) error {
			saved = &doc
			return nil
		}).
		Times(1)
	mockFirestoreClient.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, opts ...firestore.TransactionOption) error {
			return f(ctx, &firestore.Transaction{})
		}).
		Times(1)

	app := WorkspaceApp{
		Repository:                 mockDB,
		nowFunc:                    func() time.Time { return fixedNow },
		workNameTrendOpenAIBaseURL: server.URL,
	}

	err := app.UpdateWorkNameTrend(ctx, "synthetic-test-key")
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.Equal(t, repository.WorkNameTrendDoc{
		Ranking: []repository.WorkNameTrendRanking{
			{Rank: 1, Genre: "語学", Count: 2, Examples: []string{"英単語", "リスニング"}},
		},
		RankedAt: fixedNow,
	}, *saved)
}

func TestUpdateWorkNameTrend_DoesNotUpdateOrOverwriteExistingDataOnAbnormalResponse(t *testing.T) {
	existingDoc := repository.WorkNameTrendDoc{
		Ranking: []repository.WorkNameTrendRanking{
			{Rank: 1, Genre: "語学", Count: 5, Examples: []string{"英単語"}},
		},
		RankedAt: time.Date(2026, time.May, 10, 11, 0, 0, 0, time.UTC),
	}

	cases := []struct {
		name       string
		payload    map[string]any
		wantReason WorkNameTrendFailureReason
	}{
		{
			name: "incomplete response",
			payload: map[string]any{
				"id":                 "resp_inc",
				"status":             "incomplete",
				"incomplete_details": map[string]any{"reason": "max_output_tokens"},
				"output":             []any{},
			},
			wantReason: WorkNameTrendFailureIncomplete,
		},
		{
			name: "refusal response",
			payload: map[string]any{
				"id":     "resp_refusal",
				"status": "completed",
				"output": []any{map[string]any{
					"type":    "message",
					"status":  "completed",
					"content": []any{map[string]any{"type": "refusal", "refusal": "cannot comply"}},
				}},
			},
			wantReason: WorkNameTrendFailureRefusal,
		},
		{
			name:       "rankings null",
			payload:    completedMessagePayload("resp_null", `{"rankings":null}`),
			wantReason: WorkNameTrendFailureSchemaMismatch,
		},
		{
			name:       "rankings missing",
			payload:    completedMessagePayload("resp_missing", `{}`),
			wantReason: WorkNameTrendFailureSchemaMismatch,
		},
		{
			name:       "examples null",
			payload:    completedMessagePayload("resp_examples_null", `{"rankings":[{"rank":1,"genre":"語学","count":2,"examples":null}]}`),
			wantReason: WorkNameTrendFailureSchemaMismatch,
		},
		{
			name:       "invalid json",
			payload:    completedMessagePayload("resp_bad_json", `{invalid`),
			wantReason: WorkNameTrendFailureInvalidJSON,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(tc.payload); err != nil {
					t.Errorf("write provider response: %v", err)
				}
			}))
			defer server.Close()

			storedDoc := existingDoc
			mockDB := mock_myfirestore.NewMockRepository(ctrl)
			mockDB.EXPECT().ReadActiveWorkNameSeats(gomock.Any(), true).Return([]repository.SeatDoc{{WorkName: "英語"}}, nil).Times(1)
			mockDB.EXPECT().ReadActiveWorkNameSeats(gomock.Any(), false).Return([]repository.SeatDoc{}, nil).Times(1)
			// Firestore 更新やトランザクション開始が一切呼ばれないことを保証する。
			mockDB.EXPECT().FirestoreClient().Times(0)
			mockDB.EXPECT().UpdateWorkNameTrend(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

			app := WorkspaceApp{
				Repository:                 mockDB,
				workNameTrendOpenAIBaseURL: server.URL,
			}

			err := app.UpdateWorkNameTrend(context.Background(), "synthetic-test-key")
			require.Error(t, err)
			var respErr *WorkNameTrendResponseError
			require.ErrorAs(t, err, &respErr)
			assert.Equal(t, tc.wantReason, respErr.FailureReason)
			// 既存の保存済みデータは変更も空配列上書きもされない。
			assert.Equal(t, existingDoc, storedDoc)
		})
	}
}

func TestParseWorkNameTrendRankings(t *testing.T) {
	t.Run("rankings空配列は空スライスとして受理する", func(t *testing.T) {
		rankings, err := parseWorkNameTrendRankings(`{"rankings":[]}`)

		require.NoError(t, err)
		assert.NotNil(t, rankings)
		assert.Empty(t, rankings)
	})

	t.Run("valid ranking JSONは値を保持する", func(t *testing.T) {
		rankings, err := parseWorkNameTrendRankings(`{"rankings":[{"rank":1,"genre":"study","count":2,"examples":["math","english"]}]}`)

		require.NoError(t, err)
		assert.Equal(t, []repository.WorkNameTrendRanking{
			{
				Rank:     1,
				Genre:    "study",
				Count:    2,
				Examples: []string{"math", "english"},
			},
		}, rankings)
	})

	t.Run("最大5件・各5例のランキングは受理する", func(t *testing.T) {
		input := `{"rankings":[` +
			`{"rank":1,"genre":"g1","count":10,"examples":["a","b","c","d","e"]},` +
			`{"rank":2,"genre":"g2","count":8,"examples":["a"]},` +
			`{"rank":3,"genre":"g3","count":6,"examples":["a"]},` +
			`{"rank":4,"genre":"g4","count":4,"examples":["a"]},` +
			`{"rank":5,"genre":"g5","count":1,"examples":["a"]}` +
			`]}`
		rankings, err := parseWorkNameTrendRankings(input)

		require.NoError(t, err)
		require.Len(t, rankings, 5)
		assert.Equal(t, 5, rankings[4].Rank)
		assert.Equal(t, []string{"a", "b", "c", "d", "e"}, rankings[0].Examples)
	})

	invalidCases := []struct {
		name           string
		input          string
		wantReason     WorkNameTrendFailureReason
		wantValidation string
	}{
		{
			name:       "空文字",
			input:      ``,
			wantReason: WorkNameTrendFailureEmptyOutputText,
		},
		{
			name:       "空白のみ",
			input:      " \n\t ",
			wantReason: WorkNameTrendFailureEmptyOutputText,
		},
		{
			name:           "不正JSON",
			input:          `{`,
			wantReason:     WorkNameTrendFailureInvalidJSON,
			wantValidation: "syntax_error",
		},
		{
			name:           "末尾余剰JSONオブジェクト",
			input:          `{"rankings":[]}{"rankings":[]}`,
			wantReason:     WorkNameTrendFailureInvalidJSON,
			wantValidation: "trailing_tokens",
		},
		{
			name:           "末尾余剰nullトークン",
			input:          `{"rankings":[]} null`,
			wantReason:     WorkNameTrendFailureInvalidJSON,
			wantValidation: "trailing_tokens",
		},
		{
			name:           "末尾余剰ゴミ文字",
			input:          `{"rankings":[]} extra`,
			wantReason:     WorkNameTrendFailureInvalidJSON,
			wantValidation: "trailing_tokens",
		},
		{
			name:           "ルートがnull",
			input:          `null`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "root_null",
		},
		{
			name:           "ルートが配列",
			input:          `[]`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "type_mismatch",
		},
		{
			name:           "rankings欠落",
			input:          `{}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "rankings_missing_or_null",
		},
		{
			name:           "rankings null",
			input:          `{"rankings":null}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "rankings_missing_or_null",
		},
		{
			name:           "rankingsが配列ではない",
			input:          `{"rankings":"bad"}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "type_mismatch",
		},
		{
			name: "rankingsが6件以上",
			input: `{"rankings":[` +
				`{"rank":1,"genre":"g1","count":6,"examples":["a"]},` +
				`{"rank":2,"genre":"g2","count":5,"examples":["a"]},` +
				`{"rank":3,"genre":"g3","count":4,"examples":["a"]},` +
				`{"rank":4,"genre":"g4","count":3,"examples":["a"]},` +
				`{"rank":5,"genre":"g5","count":2,"examples":["a"]},` +
				`{"rank":6,"genre":"g6","count":1,"examples":["a"]}` +
				`]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "rankings_too_many",
		},
		{
			name:           "ranking要素がnull",
			input:          `{"rankings":[null]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "ranking_item_null",
		},
		{
			name:           "必須フィールドrank欠落",
			input:          `{"rankings":[{"genre":"study","count":1,"examples":["math"]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "rank_missing_or_null",
		},
		{
			name:           "必須フィールドgenre欠落",
			input:          `{"rankings":[{"rank":1,"count":1,"examples":["math"]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "genre_missing_or_null",
		},
		{
			name:           "必須フィールドcount欠落",
			input:          `{"rankings":[{"rank":1,"genre":"study","examples":["math"]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "count_missing_or_null",
		},
		{
			name:           "必須フィールドexamples欠落",
			input:          `{"rankings":[{"rank":1,"genre":"study","count":1}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "examples_missing_or_null",
		},
		{
			name:           "examples null",
			input:          `{"rankings":[{"rank":1,"genre":"study","count":1,"examples":null}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "examples_missing_or_null",
		},
		{
			name:           "examples空配列",
			input:          `{"rankings":[{"rank":1,"genre":"study","count":1,"examples":[]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "examples_length_out_of_range",
		},
		{
			name:           "examplesが6件以上",
			input:          `{"rankings":[{"rank":1,"genre":"study","count":1,"examples":["1","2","3","4","5","6"]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "examples_length_out_of_range",
		},
		{
			name:           "examples要素がnull",
			input:          `{"rankings":[{"rank":1,"genre":"study","count":1,"examples":[null]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "example_null",
		},
		{
			name:           "examples要素が空文字",
			input:          `{"rankings":[{"rank":1,"genre":"study","count":1,"examples":[""]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "example_empty",
		},
		{
			name:           "examples要素が空白のみ",
			input:          `{"rankings":[{"rank":1,"genre":"study","count":1,"examples":["  \t "]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "example_empty",
		},
		{
			name:           "genreが空文字",
			input:          `{"rankings":[{"rank":1,"genre":"","count":1,"examples":["math"]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "genre_empty",
		},
		{
			name:           "genreが空白のみ",
			input:          `{"rankings":[{"rank":1,"genre":"   ","count":1,"examples":["math"]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "genre_empty",
		},
		{
			name:           "rankが0",
			input:          `{"rankings":[{"rank":0,"genre":"study","count":1,"examples":["math"]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "rank_out_of_range",
		},
		{
			name:           "rankが6",
			input:          `{"rankings":[{"rank":6,"genre":"study","count":1,"examples":["math"]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "rank_out_of_range",
		},
		{
			name:           "rankが小数",
			input:          `{"rankings":[{"rank":1.5,"genre":"study","count":1,"examples":["math"]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "type_mismatch",
		},
		{
			name:           "rankが重複",
			input:          `{"rankings":[{"rank":1,"genre":"study","count":2,"examples":["math"]},{"rank":1,"genre":"work","count":1,"examples":["docs"]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "rank_invalid_sequence",
		},
		{
			name:           "rankが逆順",
			input:          `{"rankings":[{"rank":2,"genre":"study","count":2,"examples":["math"]},{"rank":1,"genre":"work","count":1,"examples":["docs"]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "rank_invalid_sequence",
		},
		{
			name:           "rankに欠番がある",
			input:          `{"rankings":[{"rank":1,"genre":"study","count":2,"examples":["math"]},{"rank":3,"genre":"work","count":1,"examples":["docs"]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "rank_invalid_sequence",
		},
		{
			name:           "countが0",
			input:          `{"rankings":[{"rank":1,"genre":"study","count":0,"examples":["math"]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "count_out_of_range",
		},
		{
			name:           "countが負数",
			input:          `{"rankings":[{"rank":1,"genre":"study","count":-3,"examples":["math"]}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "count_out_of_range",
		},
		{
			name:           "トップレベルに追加プロパティ",
			input:          `{"rankings":[],"extra":true}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "unknown_field",
		},
		{
			name:           "ranking要素に追加プロパティ",
			input:          `{"rankings":[{"rank":1,"genre":"study","count":1,"examples":["math"],"extra":"x"}]}`,
			wantReason:     WorkNameTrendFailureSchemaMismatch,
			wantValidation: "unknown_field",
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			rankings, err := parseWorkNameTrendRankings(tc.input)

			require.Error(t, err)
			assert.Nil(t, rankings)
			var respErr *WorkNameTrendResponseError
			require.ErrorAs(t, err, &respErr)
			assert.Equal(t, tc.wantReason, respErr.FailureReason)
			if tc.wantValidation != "" {
				assert.Equal(t, tc.wantValidation, respErr.ValidationCode)
			}
		})
	}
}

func TestNormalizeWorkNameTrendRankings(t *testing.T) {
	t.Run("nilは空スライスに正規化する", func(t *testing.T) {
		rankings := normalizeWorkNameTrendRankings(nil)

		assert.NotNil(t, rankings)
		assert.Empty(t, rankings)
	})

	t.Run("non-nilはそのまま返す", func(t *testing.T) {
		input := []repository.WorkNameTrendRanking{
			{
				Rank:     1,
				Genre:    "study",
				Count:    2,
				Examples: []string{"math", "english"},
			},
		}

		rankings := normalizeWorkNameTrendRankings(input)

		assert.Equal(t, input, rankings)
	})
}

func TestStripTrailingExampleParentheticals(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"全角かっこと全角コロン", "語学（例：英単語、TOEIC）", "語学"},
		{"半角かっこと半角コロン", "語学(例: 英単語, TOEIC)", "語学"},
		{"全角かっこに半角コロン", "語学（例: 英単語）", "語学"},
		{"半角かっこに全角コロン", "語学(例：英単語)", "語学"},
		{"コロンなしで空白区切り", "語学（例 英単語、TOEIC）", "語学"},
		{"区切りのない「例」は推測せず残す", "語学（例英単語、TOEIC）", "語学（例英単語、TOEIC）"},
		{"例外で始まり列挙の区切りを含む名前", "Java（例外処理・ログ設計）", "Java（例外処理・ログ設計）"},
		{"例題で始まり列挙の区切りを含む名前", "数学（例題集・過去問）", "数学（例題集・過去問）"},
		{"例題で始まり読点を含む名前", "数学（例題、演習）", "数学（例題、演習）"},
		{"例えば", "語学（例えば英単語）", "語学"},
		{"例のみ", "語学（例）", "語学"},
		{"かっこの前後の空白", "  語学  （ 例 ： 英単語 ）  ", "語学"},
		{"e.g.", "Study (e.g. TOEIC, math)", "Study"},
		{"e.g. 大文字とコロン", "Study（E.G.: TOEIC）", "Study"},
		{"大文字のE.G.", "Study (E.G. TOEIC)", "Study"},
		{"全角ピリオドのe．g．", "Study（e．g． TOEIC）", "Study"},
		{"e.g.のあとにコロン", "Study (e.g.: TOEIC)", "Study"},
		{"e.g.のあとにカンマ", "Study (e.g., TOEIC)", "Study"},
		{"略語のEGは名前として残す", "ガンプラ（EG）", "ガンプラ（EG）"},
		{"略語のegは名前として残す", "Study (eg)", "Study (eg)"},
		{"egに続く中身も印とみなさない", "Study (eg: TOEIC)", "Study (eg: TOEIC)"},
		{"全角ピリオドのegも印とみなさない", "Study（eg．TOEIC）", "Study（eg．TOEIC）"},
		{"egの直後に文字が続く", "Study (egg)", "Study (egg)"},
		{"e.g.だけで中身がない", "Study (e.g.)", "Study (e.g.)"},
		{"e.g.のあとが区切りだけ", "Study (e.g. )", "Study (e.g. )"},
		{"e.g.の直後に区切りなしで文字が続く", "Study (e.g.TOEIC)", "Study (e.g.TOEIC)"},
		{"for example", "Study (for example: TOEIC)", "Study"},
		{"for exampleのあとが空白", "Study (For example TOEIC)", "Study"},
		{"for examplesは印としない", "Study (for examples)", "Study (for examples)"},
		{"for exampleだけで中身がない", "Study (for example)", "Study (for example)"},
		{"例のかっこの中の入れ子", "プログラミング（例：Go（言語）、Rust）", "プログラミング"},
		{"例のかっこが連続", "語学（例：英単語）（例：TOEIC）", "語学"},
		{"名前のかっこの後ろに例", "C++（競プロ）（例：AtCoder）", "C++（競プロ）"},
		{"かっこなし", "語学", "語学"},
		{"名前そのもののかっこ", "C++（競プロ）", "C++（競プロ）"},
		{"半角の名前のかっこ", "Python (data)", "Python (data)"},
		{"例外で始まるかっこ", "実装（例外処理）", "実装（例外処理）"},
		{"例題で始まるかっこ", "数学（例題集）", "数学（例題集）"},
		{"egで始まる単語", "旅行（Egypt）", "旅行（Egypt）"},
		{"exで始まるかっこ", "仕事（ex-Google）", "仕事（ex-Google）"},
		{"例が先頭でも末尾でないかっこは残す", "（例：A）語学", "（例：A）語学"},
		{"閉じかっこが対応しない", "語学 例：英単語）", "語学 例：英単語）"},
		{"開きかっこだけ", "語学（例：英単語", "語学（例：英単語"},
		{"例のかっこだけで空になる", "（例：英単語、TOEIC）", ""},
		{"区切りのない例題だけの名前は空にならない", "（例題集・過去問）", "（例題集・過去問）"},
		{"例のかっこだけ（半角）", "(e.g. TOEIC)", ""},
		{"例のかっこが重なって空になる", "（例）（例：A）", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, stripTrailingExampleParentheticals(tc.input))
		})
	}
}

func TestParseWorkNameTrendRankings_StripsExampleParentheticalFromGenre(t *testing.T) {
	t.Run("ジャンル名の例のかっこを外し、examplesはそのまま残す", func(t *testing.T) {
		rankings, err := parseWorkNameTrendRankings(`{"rankings":[` +
			`{"rank":1,"genre":"語学（例：英単語、TOEIC）","count":3,"examples":["英単語","TOEIC"]},` +
			`{"rank":2,"genre":"C++（競プロ）","count":2,"examples":["AtCoder"]},` +
			`{"rank":3,"genre":"Study (e.g. math)","count":1,"examples":["math"]}` +
			`]}`)

		require.NoError(t, err)
		assert.Equal(t, []repository.WorkNameTrendRanking{
			{Rank: 1, Genre: "語学", Count: 3, Examples: []string{"英単語", "TOEIC"}},
			{Rank: 2, Genre: "C++（競プロ）", Count: 2, Examples: []string{"AtCoder"}},
			{Rank: 3, Genre: "Study", Count: 1, Examples: []string{"math"}},
		}, rankings)
	})

	t.Run("examplesの作業項目名にあるかっこは変更しない", func(t *testing.T) {
		rankings, err := parseWorkNameTrendRankings(`{"rankings":[{"rank":1,"genre":"語学","count":1,"examples":["英単語（例：unit1）"]}]}`)

		require.NoError(t, err)
		assert.Equal(t, []string{"英単語（例：unit1）"}, rankings[0].Examples)
	})

	t.Run("例のかっこだけのジャンル名は、外す前の名前のまま保存する", func(t *testing.T) {
		rankings, err := parseWorkNameTrendRankings(`{"rankings":[{"rank":1,"genre":"（例：英単語）","count":1,"examples":["英単語"]}]}`)

		require.NoError(t, err)
		assert.Equal(t, []repository.WorkNameTrendRanking{
			{Rank: 1, Genre: "（例：英単語）", Count: 1, Examples: []string{"英単語"}},
		}, rankings)
	})

	t.Run("例で始まる名前のかっこは残し、応答全体も受理する", func(t *testing.T) {
		rankings, err := parseWorkNameTrendRankings(`{"rankings":[` +
			`{"rank":1,"genre":"Java（例外処理・ログ設計）","count":2,"examples":["例外処理"]},` +
			`{"rank":2,"genre":"（例題集・過去問）","count":1,"examples":["過去問"]}` +
			`]}`)

		require.NoError(t, err)
		assert.Equal(t, []repository.WorkNameTrendRanking{
			{Rank: 1, Genre: "Java（例外処理・ログ設計）", Count: 2, Examples: []string{"例外処理"}},
			{Rank: 2, Genre: "（例題集・過去問）", Count: 1, Examples: []string{"過去問"}},
		}, rankings)
	})
}

func TestUpdateWorkNameTrend_SavesGenreWithoutExampleParenthetical(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(completedMessagePayload(
			"resp_genre_with_example",
			`{"rankings":[{"rank":1,"genre":"語学（例：英単語、リスニング）","count":2,"examples":["英単語","リスニング"]}]}`,
		)); err != nil {
			t.Errorf("write provider response: %v", err)
		}
	}))
	defer server.Close()

	fixedNow := time.Date(2026, time.May, 10, 12, 0, 0, 0, time.UTC)
	mockDB := mock_myfirestore.NewMockRepository(ctrl)
	mockFirestoreClient := mock_myfirestore.NewMockDBClient(ctrl)

	mockDB.EXPECT().ReadActiveWorkNameSeats(gomock.Any(), true).Return([]repository.SeatDoc{{WorkName: "英単語"}}, nil).Times(1)
	mockDB.EXPECT().ReadActiveWorkNameSeats(gomock.Any(), false).Return([]repository.SeatDoc{{WorkName: "リスニング"}}, nil).Times(1)
	mockDB.EXPECT().FirestoreClient().Return(mockFirestoreClient).Times(1)

	var saved *repository.WorkNameTrendDoc
	mockDB.EXPECT().UpdateWorkNameTrend(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, tx *firestore.Transaction, doc repository.WorkNameTrendDoc) error {
			saved = &doc
			return nil
		}).
		Times(1)
	mockFirestoreClient.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, opts ...firestore.TransactionOption) error {
			return f(ctx, &firestore.Transaction{})
		}).
		Times(1)

	app := WorkspaceApp{
		Repository:                 mockDB,
		nowFunc:                    func() time.Time { return fixedNow },
		workNameTrendOpenAIBaseURL: server.URL,
	}

	require.NoError(t, app.UpdateWorkNameTrend(context.Background(), "synthetic-test-key"))
	require.NotNil(t, saved)
	assert.Equal(t, repository.WorkNameTrendDoc{
		Ranking: []repository.WorkNameTrendRanking{
			{Rank: 1, Genre: "語学", Count: 2, Examples: []string{"英単語", "リスニング"}},
		},
		RankedAt: fixedNow,
	}, *saved)
}
