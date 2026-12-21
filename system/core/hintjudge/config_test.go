package hintjudge

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func envOf(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestModeFromEnv(t *testing.T) {
	tests := []struct {
		name      string
		env       map[string]string
		wantMode  Mode
		wantKey   string
		wantIssue Issue
	}{
		{"unset_is_off", nil, ModeOff, "", IssueNone},
		{"unset_ignores_the_api_key", map[string]string{EnvAPIKey: "k"}, ModeOff, "", IssueNone},
		{"empty_is_off", map[string]string{EnvMode: ""}, ModeOff, "", IssueNone},
		{"off", map[string]string{EnvMode: "off", EnvAPIKey: "k"}, ModeOff, "", IssueNone},
		{"count_with_key", map[string]string{EnvMode: "count", EnvAPIKey: " k "}, ModeCount, "k", IssueNone},
		{"count_is_case_insensitive", map[string]string{EnvMode: " Count ", EnvAPIKey: "k"}, ModeCount, "k", IssueNone},
		{"count_without_key", map[string]string{EnvMode: "count"}, ModeOff, "", IssueMissingAPIKey},
		{"count_with_blank_key", map[string]string{EnvMode: "count", EnvAPIKey: "  "}, ModeOff, "", IssueMissingAPIKey},
		{"reply_mode_does_not_exist", map[string]string{EnvMode: "reply", EnvAPIKey: "k"}, ModeOff, "", IssueInvalidMode},
		{"garbage", map[string]string{EnvMode: "1", EnvAPIKey: "k"}, ModeOff, "", IssueInvalidMode},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mode, key, issue := ModeFromEnv(envOf(tt.env))
			assert.Equal(t, tt.wantMode, mode)
			assert.Equal(t, tt.wantKey, key)
			assert.Equal(t, tt.wantIssue, issue)
		})
	}
}
