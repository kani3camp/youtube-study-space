package utils

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDetectSeatNumberHint(t *testing.T) {
	tests := []struct {
		name    string
		message string
		want    SeatNumberHint
		wantOK  bool
	}{
		// 案内する
		{name: "in_number", message: "!in 117", want: SeatNumberHint{SeatID: 117}, wantOK: true},
		{name: "in_one_digit", message: "!in 1", want: SeatNumberHint{SeatID: 1}, wantOK: true},
		{name: "in_number_with_min", message: "!in 117 min 60", want: SeatNumberHint{SeatID: 117}, wantOK: true},
		{name: "in_number_with_min_equals", message: "!in 117 min=60", want: SeatNumberHint{SeatID: 117}, wantOK: true},
		{name: "in_min_before_number", message: "!in min 60 117", want: SeatNumberHint{SeatID: 117}, wantOK: true},
		{name: "in_number_with_order", message: "!in 117 order 3", want: SeatNumberHint{SeatID: 117}, wantOK: true},
		{name: "in_number_with_min_then_extra_min", message: "!in 117 min 60 min", want: SeatNumberHint{SeatID: 117}, wantOK: true},
		{name: "in_upper_case_command", message: "!IN 117", want: SeatNumberHint{SeatID: 117}, wantOK: true},
		{name: "in_full_width_prefix_and_space", message: "！in　117", want: SeatNumberHint{SeatID: 117}, wantOK: true},
		{name: "in_leading_zero_is_normalized", message: "!in 007", want: SeatNumberHint{SeatID: 7}, wantOK: true},
		{name: "member_in", message: "/in 3", want: SeatNumberHint{SeatID: 3, IsMemberSeat: true}, wantOK: true},
		{name: "member_in_full_width_slash", message: "／in 3", want: SeatNumberHint{SeatID: 3, IsMemberSeat: true}, wantOK: true},

		// 案内しない
		{name: "in_work_option", message: "!in work 117"},
		{name: "in_work_option_equals", message: "!in work=117"},
		{name: "in_min_then_work_option", message: "!in min 60 work 117"},
		{name: "work_command", message: "!work 117"},
		{name: "member_work_command", message: "/work 3"},
		{name: "in_number_then_words", message: "!in 117 過去問"},
		{name: "in_words_then_number", message: "!in 過去問 117"},
		{name: "in_two_numbers", message: "!in 117 118"},
		{name: "in_four_digits", message: "!in 1234"},
		{name: "in_four_digits_leading_zero", message: "!in 0117"},
		{name: "in_zero", message: "!in 0"},
		{name: "in_negative", message: "!in -3"},
		{name: "in_full_width_digits", message: "!in １１７"},
		{name: "in_number_with_unit", message: "!in 117番"},
		{name: "in_only", message: "!in"},
		{name: "in_only_min", message: "!in min 60"},
		{name: "in_number_then_min_without_value", message: "!in 30 min"},
		{name: "in_number_then_min_equals_without_value", message: "!in 30 min="},
		{name: "in_number_then_order_and_min_without_value", message: "!in 30 order 3 min"},
		{name: "in_number_then_order_and_short_min_without_value", message: "!in 30 o 3 m"},
		{name: "in_number_min_then_work_without_value", message: "!in 117 min 60 work"},
		{name: "in_number_min_then_short_work_without_value", message: "!in 117 min 60 w"},
		{name: "member_in_number_then_min_without_value", message: "/in 3 min"},
		{name: "in_invalid_min", message: "!in 117 min=abc"},
		{name: "seat_number_command", message: "!117"},
		{name: "member_seat_number_command", message: "/3"},
		{name: "other_command", message: "!change 117"},
		{name: "not_command", message: "in 117"},
		{name: "empty", message: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := DetectSeatNumberHint(tt.message)

			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

// 判定は、パーサーが作業名として読み取った結果と同じ文字列を見る。パーサーの結果は変えない。
func TestDetectSeatNumberHint_AgreesWithParserWorkName(t *testing.T) {
	for _, message := range []string{"!in 117", "!in 117 min 60", "!in min 60 117", "!in work 117", "!in 117 過去問"} {
		details, errMessage := ParseCommandWithOptions(message, false, ParseOptions{})
		if !assert.Empty(t, errMessage, message) {
			continue
		}
		hint, ok := DetectSeatNumberHint(message)
		if ok {
			assert.Equal(t, In, details.CommandType, message)
			assert.False(t, details.InOption.IsSeatIDSet, message)
			assert.Equal(t, hint.SeatID, mustAtoi(t, details.InOption.MinWorkOrderOption.WorkName), message)
		}
	}
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	n := 0
	for _, r := range s {
		if r < '0' || '9' < r {
			t.Fatalf("not a number: %q", s)
		}
		n = n*10 + int(r-'0')
	}
	return n
}
