package utils

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
)

func captureParserProcessLogs(t *testing.T) *bytes.Buffer {
	t.Helper()

	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}

func TestParseCommandProcessLogsExcludeMessageText(t *testing.T) {
	const privateText = "PRIVATE_CHAT_BODY_986"
	testCases := []struct {
		name         string
		input        string
		isMember     bool
		wantType     CommandType
		wantWorkName string
	}{
		{
			name:         "command",
			input:        "!in work " + privateText,
			wantType:     In,
			wantWorkName: privateText,
		},
		{
			name:     "non-command",
			input:    "普通の発言 " + privateText,
			wantType: NotCommand,
		},
		{
			name:         "emoji command",
			input:        TestEmojiIn0 + TestEmojiWork0 + privateText,
			isMember:     true,
			wantType:     In,
			wantWorkName: privateText,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureParserProcessLogs(t)

			details, errMessage := ParseCommand(tc.input, tc.isMember)

			assert.Empty(t, errMessage)
			if assert.NotNil(t, details) {
				assert.Equal(t, tc.wantType, details.CommandType)
				if tc.wantWorkName != "" {
					if assert.NotNil(t, details.InOption.MinWorkOrderOption) {
						assert.Equal(t, tc.wantWorkName, details.InOption.MinWorkOrderOption.WorkName)
					}
				}
			}
			assert.NotContains(t, logs.String(), privateText)
			assert.NotContains(t, logs.String(), "fullString")
		})
	}
}
