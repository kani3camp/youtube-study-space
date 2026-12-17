package repository

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// 文書に欄がない bool 項目だけを返す。false が入っている項目は、欄があるので含めない。
func TestMissingConstantsBoolFields(t *testing.T) {
	tests := []struct {
		name string
		data map[string]any
		want []string
	}{
		{name: "both_present_with_false", data: map[string]any{"youtube-membership-enabled": false, "fixed-max-seats-enabled": false}},
		{name: "both_present_with_true", data: map[string]any{"youtube-membership-enabled": true, "fixed-max-seats-enabled": true}},
		{name: "one_missing", data: map[string]any{"youtube-membership-enabled": false}, want: []string{"FixedMaxSeatsEnabled"}},
		{name: "null_is_missing", data: map[string]any{"youtube-membership-enabled": nil, "fixed-max-seats-enabled": true}, want: []string{"YoutubeMembershipEnabled"}},
		{name: "empty_document", data: map[string]any{}, want: []string{"YoutubeMembershipEnabled", "FixedMaxSeatsEnabled"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, missingConstantsBoolFields(tt.data))
		})
	}
}
