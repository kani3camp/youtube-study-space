package hintjudge

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestClassify_SendsOnlyOrdinaryMessages(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string // 送るときは本文、送らないときは空
	}{
		{"ordinary_japanese", "どうやって参加するの？", "どうやって参加するの？"},
		{"ordinary_english", "How do I get a seat?", "How do I get a seat?"},
		{"surrounding_spaces_are_trimmed", "  参加したいです  ", "参加したいです"},
		{"exactly_200_runes", strings.Repeat("あ", 200), strings.Repeat("あ", 200)},
		{"short_digits_are_allowed", "117番に座りたい", "117番に座りたい"},
		{"a_few_separated_numbers_are_allowed", "in 117 for 30 min", "in 117 for 30 min"},
		{"digits_split_by_words_are_not_a_run", "090 and 1234 and 5678", "090 and 1234 and 5678"},
		{"sentence_with_a_decimal_number", "3.5 hours studied", "3.5 hours studied"},
		{"decimal_hours_in_japanese", "1.5時間 数学", "1.5時間 数学"},
		{"sentence_ending_with_a_japanese_period", "宿題を終える。", "宿題を終える。"},
		{"slash_with_spaces", "数学 / 英語", "数学 / 英語"},
		{"price_after_a_space", "ランチ ¥500 で数学", "ランチ ¥500 で数学"},
		{"keycap_next_to_words", "1️⃣ 番に座りたい", "1️⃣ 番に座りたい"},
		{"ordinary_work_name", "資格の勉強 30分", "資格の勉強 30分"},
		{"sentence_ending_with_a_period", "英語の長文を読んだ。", "英語の長文を読んだ。"},
		{"period_followed_by_a_space", "英語の長文。 数学も", "英語の長文。 数学も"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cleaned, reason := classify(Message{Text: tt.text})
			assert.Empty(t, reason)
			assert.Equal(t, tt.want, cleaned)
		})
	}
}

func TestClassify_NeverSends(t *testing.T) {
	tests := []struct {
		name               string
		text               string
		isModeratorOrOwner bool
		isBot              bool
		guidedByRule       bool
		ngWordUnchecked    bool
		want               SkipReason
	}{
		{name: "half_width_bang", text: "!in", want: SkipCommandPrefix},
		{name: "full_width_bang", text: "！in", want: SkipCommandPrefix},
		{name: "slash", text: "/in", want: SkipCommandPrefix},
		{name: "full_width_slash", text: "／in", want: SkipCommandPrefix},
		{name: "prefix_after_leading_spaces", text: "  !in", want: SkipCommandPrefix},
		{name: "guided_by_rule", text: "iseat", guidedByRule: true, want: SkipRuleHint},
		{name: "moderator_or_owner", text: "どうやって参加するの？", isModeratorOrOwner: true, want: SkipModeratorOrOwner},
		{name: "bot_itself", text: "どうやって参加するの？", isBot: true, want: SkipBot},
		{name: "empty", text: "", want: SkipEmpty},
		{name: "spaces_only", text: " 　 ", want: SkipEmpty},
		{name: "emoji_only", text: "🙂🙂", want: SkipEmpty},
		{name: "bang_then_symbols", text: "!?…", want: SkipCommandPrefix},
		{name: "punctuation_only", text: "？？？", want: SkipEmpty},
		{name: "201_runes", text: strings.Repeat("あ", 201), want: SkipTooLong},
		{name: "url_with_scheme", text: "ここ見て https://example.com/path", want: SkipSensitive},
		{name: "url_without_scheme", text: "example.com を見てね", want: SkipSensitive},
		{name: "idn_label_ending_with_a_combining_mark", text: "हिन्दी.com を見てね", want: SkipSensitive},
		{name: "idn_label_ending_with_a_geresh", text: "אב׳.com を見てね", want: SkipSensitive},
		{name: "idn_with_an_ideographic_full_stop", text: "ตัวอย่าง。ไทย を見てね", want: SkipSensitive},
		{name: "name_outside_the_public_suffix_list", text: "nas.local/資料を見てね", want: SkipSensitive},
		{name: "tld_followed_by_a_particle", text: "例え.みんなの資料を見てね", want: SkipSensitive},
		{name: "tld_followed_by_a_hyphen", text: "example.com-資料を見てね", want: SkipSensitive},
		{name: "joined_period_in_an_ordinary_sentence", text: "英語の長文。数学も", want: SkipSensitive},
		{name: "chapter_and_section", text: "第3章.練習問題", want: SkipSensitive},
		{name: "short_ipv4_address", text: "10.0.0.1 を見てね", want: SkipSensitive},
		{name: "ipv6_loopback", text: "::1", want: SkipSensitive},
		{name: "ipv6_link_local", text: "fe80::1 を見てね", want: SkipSensitive},
		{name: "host_with_a_port", text: "localhost:8080 を見てね", want: SkipSensitive},
		{name: "unc_path", text: `\\study-nas\materials を見てね`, want: SkipSensitive},
		{name: "path", text: "nas/share を見てね", want: SkipSensitive},
		{name: "unc_path_with_yen_signs", text: "¥¥study-nas¥materials を見てね", want: SkipSensitive},
		{name: "lookalike_dot_without_normalization", text: "例え\u2024com を見てね", want: SkipSensitive},
		{name: "url_www", text: "www.example を見てね", want: SkipSensitive},
		{name: "short_url", text: "youtu.be/abc", want: SkipSensitive},
		{name: "email", text: "連絡は taro.sample@example.org まで", want: SkipSensitive},
		{name: "at_mention", text: "@someone こんにちは", want: SkipSensitive},
		{name: "full_width_at_mention", text: "＠someone こんにちは", want: SkipSensitive},
		{name: "phone_hyphenated", text: "090-1234-5678 にかけて", want: SkipSensitive},
		{name: "phone_plain", text: "09012345678", want: SkipSensitive},
		{name: "phone_full_width_digits", text: "０９０１２３４５６７８", want: SkipSensitive},
		{name: "phone_with_spaces", text: "電話は 090 1234 5678 です", want: SkipSensitive},
		{name: "seven_digits_exactly", text: "1234567", want: SkipSensitive},
		// URL は、トップレベルドメインの一覧に頼らず、ドメイン名らしい形を広く除く。
		{name: "url_unlisted_tld", text: "参加 forms.gle/abc", want: SkipSensitive},
		{name: "url_unlisted_tld_without_path", text: "see sample.museum please", want: SkipSensitive},
		{name: "url_with_hyphenated_host", text: "my-site.example.dev", want: SkipSensitive},
		{name: "url_full_width", text: "ｆｏｒｍｓ．ｇｌｅ／ａｂｃ を見て", want: SkipSensitive},
		{name: "url_full_width_scheme", text: "ｈｔｔｐｓ：／／ｅｘａｍｐｌｅ．ｃｏｍ", want: SkipSensitive},
		// 電話番号は、区切りが連続しても桁数を通算し、全角の数字・区切りも同じに扱う。
		{name: "phone_spaced_hyphens", text: "電話 090 - 1234 - 5678", want: SkipSensitive},
		{name: "phone_no_break_space", text: "電話 090\u00a01234\u00a05678", want: SkipSensitive},
		{name: "phone_halfwidth_prolonged_sound", text: "電話 ０９０ｰ１２３４ｰ５６７８", want: SkipSensitive},
		{name: "phone_halfwidth_middle_dot", text: "電話 090･1234･5678", want: SkipSensitive},
		{name: "phone_slashes", text: "電話 090/1234/5678", want: SkipSensitive},
		{name: "phone_zero_width_space", text: "電話 090\u200b1234\u200b5678", want: SkipSensitive},
		{name: "url_ideographic_full_stop", text: "参加 forms。gle/abc", want: SkipSensitive},
		{name: "url_japanese_domain", text: "参加 例え.jp/abc", want: SkipSensitive},
		{name: "phone_parentheses", text: "(090) 1234-5678", want: SkipSensitive},
		{name: "phone_full_width_separators", text: "０９０－１２３４－５６７８", want: SkipSensitive},
		{name: "phone_full_width_spaced", text: "０９０　－　１２３４　－　５６７８", want: SkipSensitive},
		{name: "phone_international", text: "+81 90-1234-5678", want: SkipSensitive},
		{name: "phone_as_keycaps", text: "0️⃣9️⃣0️⃣1️⃣2️⃣3️⃣4️⃣5️⃣", want: SkipEmpty},
		// 絵文字と同じ扱いにする囲み数字。
		{name: "keycap_digit_only", text: "1️⃣", want: SkipEmpty},
		{name: "keycap_without_variation_selector", text: "1⃣ 2⃣", want: SkipEmpty},
		// 200 文字の判定は、前後の空白を除く前の長さで行う。
		{name: "200_runes_with_surrounding_spaces", text: " " + strings.Repeat("あ", 200) + " ", want: SkipTooLong},
		{name: "ng_word_unchecked", text: "どうやって参加するの？", ngWordUnchecked: true, want: SkipNGWord},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cleaned, reason := classify(Message{Text: tt.text, IsModeratorOrOwner: tt.isModeratorOrOwner, IsBot: tt.isBot, GuidedByRule: tt.guidedByRule, NGWordUnchecked: tt.ngWordUnchecked})
			assert.Equal(t, tt.want, reason)
			assert.Empty(t, cleaned)
		})
	}
}
