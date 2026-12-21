package utils

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDetectMissingPrefixHint(t *testing.T) {
	addPrefix := func(example string) MissingPrefixHint {
		return MissingPrefixHint{Kind: MissingPrefixHintAddPrefix, Example: example}
	}
	seatOrAnySeat := func(seatID int) MissingPrefixHint {
		return MissingPrefixHint{Kind: MissingPrefixHintSeatOrAnySeat, SeatID: seatID}
	}
	none := MissingPrefixHint{}

	tests := []struct {
		name  string
		input string
		want  MissingPrefixHint
	}{
		// `!` を `i` と打ち間違えた形
		{name: "i_seat", input: "iseat", want: addPrefix("!seat")},
		{name: "i_in", input: "iin", want: addPrefix("!in")},
		{name: "i_out", input: "iout", want: addPrefix("!out")},
		{name: "i_info", input: "iinfo", want: addPrefix("!info")},
		{name: "i_break", input: "ibreak", want: addPrefix("!break")},
		{name: "i_resume", input: "iresume", want: addPrefix("!resume")},
		{name: "i_clear", input: "iclear", want: addPrefix("!clear")},
		{name: "i_seat_uppercase", input: "ISEAT", want: addPrefix("!seat")},
		{name: "i_seat_mixed_case", input: "iSeat", want: addPrefix("!seat")},
		{name: "i_seat_surrounding_spaces", input: "  iseat　", want: addPrefix("!seat")},

		{name: "i_my", input: "imy", want: addPrefix("!my min 60")},
		{name: "i_change", input: "ichange", want: addPrefix("!change work …")},
		{name: "i_work", input: "iWork", want: addPrefix("!work …")},
		{name: "i_report", input: "ireport", want: addPrefix("!report …")},
		{name: "i_more", input: "imore", want: addPrefix("!more")},
		{name: "i_okawari", input: "iokawari", want: addPrefix("!okawari")},
		{name: "i_rest", input: "irest", want: addPrefix("!rest")},
		{name: "i_chill", input: "ichill", want: addPrefix("!chill")},
		{name: "i_order", input: "iorder", want: addPrefix("!order 1")},
		{name: "i_clr", input: "iclr", want: addPrefix("!clr")},

		// `!` を `i` と打ち間違え、引数も付けた形
		{name: "i_in_number", input: "iin 117", want: seatOrAnySeat(117)},
		{name: "i_more_number", input: "imore 30", want: addPrefix("!more 30")},
		{name: "i_order_number", input: "iorder 3", want: addPrefix("!order 3")},
		{name: "i_in_option", input: "iin work=数学", want: addPrefix("!in work …")},

		// in <席番号>
		{name: "in_number", input: "in 117", want: seatOrAnySeat(117)},
		{name: "in_one_digit", input: "in 7", want: seatOrAnySeat(7)},
		{name: "in_uppercase", input: "IN 117", want: seatOrAnySeat(117)},
		{name: "in_full_width_digits", input: "in １１７", want: seatOrAnySeat(117)},
		{name: "in_mixed_width_digits", input: "in 1１7", want: seatOrAnySeat(117)},
		{name: "in_full_width_space", input: "in　117", want: seatOrAnySeat(117)},
		{name: "in_multiple_spaces", input: "in   117", want: seatOrAnySeat(117)},
		{name: "in_surrounding_spaces", input: "　in 117 ", want: seatOrAnySeat(117)},
		{name: "in_leading_zeros_are_normalized", input: "in 007", want: seatOrAnySeat(7)},

		// more / break / order <数字>
		{name: "more_number", input: "more 30", want: addPrefix("!more 30")},
		{name: "break_number", input: "break 30", want: addPrefix("!break 30")},
		{name: "order_number", input: "order 3", want: addPrefix("!order 3")},
		{name: "more_uppercase", input: "MORE 30", want: addPrefix("!more 30")},
		{name: "break_full_width_digits", input: "break ３０", want: addPrefix("!break 30")},
		{name: "order_full_width_space", input: "order　3", want: addPrefix("!order 3")},

		// コマンド名だけ
		{name: "in_only", input: "in", want: addPrefix("!in")},
		{name: "in_only_uppercase", input: " IN ", want: addPrefix("!in")},
		{name: "out_only", input: "out", want: addPrefix("!out")},
		{name: "break_only", input: "break", want: addPrefix("!break")},
		{name: "resume_only", input: "resume", want: addPrefix("!resume")},
		{name: "info_only", input: "info", want: addPrefix("!info")},
		{name: "seat_only", input: "seat", want: addPrefix("!seat")},

		// コマンド名 + オプション
		{name: "in_work_equal", input: "in work=簿記 min=45", want: addPrefix("!in work …")},
		{name: "in_work_space", input: "In work 数学", want: addPrefix("!in work …")},
		{name: "in_work_url_is_not_repeated", input: "in work=https://example.com", want: addPrefix("!in work …")},
		{name: "in_min_first", input: "in min=120 work=レポート", want: addPrefix("!in min 120")},
		{name: "in_full_width_equal", input: "in work＝数学", want: addPrefix("!in work …")},
		{name: "change_work", input: "change work=世界史", want: addPrefix("!change work …")},
		{name: "more_min", input: "more min 30", want: addPrefix("!more min 30")},
		{name: "break_min", input: "break min=10", want: addPrefix("!break min 10")},

		// 反応しない: オプションの値がない、使えないオプション、普通の文
		{name: "in_work_without_value", input: "in work", want: none},
		{name: "in_work_empty_value", input: "in work=", want: none},
		{name: "in_min_not_number", input: "in min=abc", want: none},
		{name: "break_work", input: "break work=散歩", want: none},
		{name: "in_order_to", input: "in order to pass the exam", want: none},

		// 反応しない: 単独で普通の返事や感想になりうる語
		{name: "more_only", input: "more", want: none},
		{name: "clear_only", input: "clear", want: none},
		{name: "rest_only", input: "rest", want: none},
		{name: "chill_only", input: "chill", want: none},
		{name: "work_only", input: "work", want: none},
		{name: "order_only", input: "order", want: none},
		{name: "change_only", input: "change", want: none},
		{name: "i_only", input: "i", want: none},
		// 終了したランク機能は、`!` の付け忘れも案内しない。
		{name: "rank_only_is_retired", input: "rank", want: none},
		{name: "i_rank_is_retired", input: "irank", want: none},

		// 反応しない: 普通の会話
		{name: "in_with_unit", input: "in 10 min", want: none},
		{name: "in_place_name", input: "in Tokyo", want: none},
		{name: "in_year", input: "in 2026", want: none},
		{name: "in_four_digits", input: "in 1234", want: none},
		{name: "in_zero", input: "in 0", want: none},
		{name: "in_number_with_suffix", input: "in 117a", want: none},
		{name: "in_negative_number", input: "in -5", want: none},
		{name: "in_decimal_number", input: "in 1.5", want: none},
		{name: "more_coffee", input: "more coffee", want: none},
		{name: "more_four_digits", input: "more 1000", want: none},
		{name: "break_time", input: "break time", want: none},
		{name: "order_with_object", input: "order 3 pizzas", want: none},
		{name: "break_with_unit", input: "break 30 min", want: none},
		{name: "im_in", input: "I'm in", want: none},
		{name: "iwork_sentence", input: "iwork on math", want: none},
		{name: "iphone", input: "iPhone", want: none},
		{name: "number_only", input: "3", want: none},
		{name: "full_width_number_only", input: "１１７", want: none},
		{name: "emoji_only", input: "🙂", want: none},
		{name: "emoji_string_only", input: "🔥🔥🔥", want: none},
		{name: "url", input: "https://example.com/in/117", want: none},
		{name: "empty", input: "", want: none},
		{name: "spaces_only", input: "  　 ", want: none},

		// 反応しない: i + コマンド名に、数字でもオプションでもない語が続く形、i の前後に余計な文字がある形
		{name: "iseat_with_argument", input: "iseat d", want: none},
		{name: "iin_with_work_name", input: "iin 数学", want: none},
		{name: "i_space_seat", input: "i seat", want: none},
		{name: "seat_with_trailing_char", input: "iseats", want: none},

		// 反応しない: モデレーター専用コマンド
		{name: "ikick", input: "ikick", want: none},
		{name: "icheck", input: "icheck", want: none},
		{name: "iblock", input: "iblock", want: none},
		{name: "kick_number", input: "kick 5", want: none},
		{name: "check_number", input: "check 5", want: none},
		{name: "block_number", input: "block 5", want: none},

		// 反応しない: 既にプレフィックスがある発言（通常の解析に任せる）
		{name: "bang_in_number", input: "!in 117", want: none},
		{name: "bang_iseat", input: "!iseat", want: none},
		{name: "slash_in_number", input: "/in 117", want: none},

		// ASCII 以外は大文字小文字の畳み込みをしない（ſ U+017F は ASCII の s に畳み込まない）。
		{name: "long_s_is_not_folded", input: "i\u017feat", want: none},
		{name: "full_width_latin", input: "ｉｎ 117", want: none},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, DetectMissingPrefixHint(FormatStringToParse(tt.input)))
		})
	}
}

// 判定は、整形後の発言が ParseCommand でコマンドとして扱われないものにだけ案内する。
// マイページのコマンド名（app など）は、普通の単語や名前として発言されうる。さらに、マイページは環境変数で有効にするまで
// 告知しないため、`!` の付け忘れの案内の対象にしない。
func TestDetectMissingPrefixHint_IgnoresMyPageCommandNames(t *testing.T) {
	for _, input := range []string{"app", "App", "mypage", "page", "my page", "iapp", "imypage", "ipage", "app 30", "page min 30", "page work=数学"} {
		t.Run(input, func(t *testing.T) {
			assert.Equal(t, MissingPrefixHint{}, DetectMissingPrefixHint(FormatStringToParse(input)))
		})
	}
}

func TestDetectMissingPrefixHint_OnlyForNotCommand(t *testing.T) {
	inputs := []string{"iseat", "iin", "in 117", "more 30", "break 30", "order 3", "!in 117", "/in 117", "!seat", "in", "out", "in work=数学", "break min 10"}
	for _, input := range inputs {
		t.Run(input, func(t *testing.T) {
			hint := DetectMissingPrefixHint(FormatStringToParse(input))
			if hint.Kind == MissingPrefixHintNone {
				return
			}
			details, message := ParseCommand(input, false)
			assert.Empty(t, message)
			assert.Equal(t, NotCommand, details.CommandType)
		})
	}
}

// 案内した書き方をそのまま打てば、コマンドとして解析できる。
func TestDetectMissingPrefixHint_ExampleIsValidCommand(t *testing.T) {
	inputs := []string{"in 117", "more 30", "break 30", "order 3"}
	for name := range missingPrefixTypoExamples {
		inputs = append(inputs, "i"+name)
	}
	for name := range missingPrefixBareCommands {
		inputs = append(inputs, name)
	}
	for name, options := range missingPrefixOptionCommands {
		for _, option := range options {
			inputs = append(inputs, name+" "+option+"=30")
		}
	}
	for _, input := range inputs {
		t.Run(input, func(t *testing.T) {
			hint := DetectMissingPrefixHint(FormatStringToParse(input))
			examples := []string{hint.Example}
			if hint.Kind == MissingPrefixHintSeatOrAnySeat {
				examples = []string{CommandPrefix + strconv.Itoa(hint.SeatID), InCommand}
			}
			for _, example := range examples {
				details, message := ParseCommand(example, false)
				require.Empty(t, message)
				assert.NotContains(t, []CommandType{NotCommand, InvalidCommand}, details.CommandType)
			}
		})
	}
}
