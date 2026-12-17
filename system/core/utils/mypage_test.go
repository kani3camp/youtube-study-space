package utils

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/i18n"
)

const testMyPageUTM = "utm_source=youtube&utm_medium=live_chat&utm_campaign=mypage&utm_content=bot_command"

func TestBuildMyPageEntryURL_BuildsFixedUTMURL(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "path_slash", raw: "https://example.com/", want: "https://example.com/?" + testMyPageUTM},
		{name: "empty_path_gets_slash", raw: "https://example.com", want: "https://example.com/?" + testMyPageUTM},
		{name: "keeps_path", raw: "https://example.com/mypage", want: "https://example.com/mypage?" + testMyPageUTM},
		{name: "trims_surrounding_whitespace", raw: "  https://example.com/\n", want: "https://example.com/?" + testMyPageUTM},
		{name: "keeps_port", raw: "https://example.com:8443/", want: "https://example.com:8443/?" + testMyPageUTM},
		{name: "scheme_is_case_insensitive", raw: "HTTPS://example.com/", want: "https://example.com/?" + testMyPageUTM},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := BuildMyPageEntryURL(tt.raw)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestBuildMyPageEntryURL_UnsetIsNotAnError(t *testing.T) {
	for _, raw := range []string{"", " ", "\t\n"} {
		got, err := BuildMyPageEntryURL(raw)
		require.NoError(t, err)
		assert.Empty(t, got)
	}
}

func TestBuildMyPageEntryURL_RejectsUnsafeValuesWithoutEchoingThem(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr error
	}{
		{name: "http", raw: "http://example.com/", wantErr: ErrMyPageEntryURLNotHTTPS},
		{name: "no_scheme", raw: "example.com/mypage", wantErr: ErrMyPageEntryURLNotHTTPS},
		{name: "other_scheme", raw: "javascript:alert(1)", wantErr: ErrMyPageEntryURLNotHTTPS},
		{name: "protocol_relative", raw: "//example.com/", wantErr: ErrMyPageEntryURLNotHTTPS},
		{name: "no_host", raw: "https:///mypage", wantErr: ErrMyPageEntryURLNotHTTPS},
		{name: "opaque", raw: "https:example.com", wantErr: ErrMyPageEntryURLNotHTTPS},
		{name: "user_info", raw: "https://user:secret@example.com/", wantErr: ErrMyPageEntryURLHasExtras},
		{name: "empty_user_info", raw: "https://@example.com/", wantErr: ErrMyPageEntryURLHasExtras},
		{name: "query", raw: "https://example.com/?token=secret", wantErr: ErrMyPageEntryURLHasExtras},
		{name: "empty_query", raw: "https://example.com/?", wantErr: ErrMyPageEntryURLHasExtras},
		{name: "fragment", raw: "https://example.com/#secret", wantErr: ErrMyPageEntryURLHasExtras},
		{name: "empty_fragment", raw: "https://example.com/#", wantErr: ErrMyPageEntryURLHasExtras},
		{name: "inner_space", raw: "https://example.com/my page", wantErr: ErrMyPageEntryURLUnparsable},
		{name: "control_character", raw: "https://example.com/\x00", wantErr: ErrMyPageEntryURLUnparsable},
		{name: "non_ascii_host", raw: "https://例え.jp/", wantErr: ErrMyPageEntryURLUnparsable},
		{name: "backslash", raw: `https://example.com\evil/`, wantErr: ErrMyPageEntryURLUnparsable},
		{name: "bad_port", raw: "https://example.com:port/", wantErr: ErrMyPageEntryURLUnparsable},
		{name: "too_long_after_escaping", raw: "https://example.com/" + strings.Repeat("|", 43), wantErr: ErrMyPageEntryURLTooLong},
		{name: "too_long", raw: "https://example.com/" + strings.Repeat("a", 64), wantErr: ErrMyPageEntryURLTooLong},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := BuildMyPageEntryURL(tt.raw)
			require.ErrorIs(t, err, tt.wantErr)
			assert.Empty(t, got)
			for _, secret := range []string{"secret", "example", "evil"} {
				assert.NotContains(t, err.Error(), secret, "エラーに設定値を含めない")
			}
		})
	}
}

func TestParseCommandWithOptions_MyPage(t *testing.T) {
	enabled := ParseOptions{MyPageEnabled: true}
	myPage := &CommandDetails{CommandType: MyPage}

	tests := []struct {
		name  string
		input string
		want  *CommandDetails
	}{
		{name: "app", input: "!app", want: myPage},
		{name: "mypage", input: "!mypage", want: myPage},
		{name: "page", input: "!page", want: myPage},
		{name: "my_page", input: "!my page", want: myPage},
		{name: "upper_case", input: "!APP", want: myPage},
		{name: "mixed_case_alias", input: "!MyPage", want: myPage},
		{name: "my_upper_case_command_name", input: "!MY page", want: myPage},
		{name: "full_width_prefix_and_space", input: "！my　page", want: myPage},
		{name: "extra_spaces", input: "!my   page  ", want: myPage},
		{name: "arguments_are_ignored", input: "!app please", want: myPage},
		{name: "member_prefix_is_not_supported", input: "/app", want: &CommandDetails{CommandType: InvalidCommand}},
		{name: "without_prefix", input: "app", want: &CommandDetails{CommandType: NotCommand}},
		{name: "prefix_lookalike_command", input: "!apps", want: &CommandDetails{CommandType: InvalidCommand}},
		{name: "my_page_is_case_sensitive_like_other_my_options", input: "!my Page", want: &CommandDetails{CommandType: My, MyOptions: []MyOption{}}},
		{name: "my_pages", input: "!my pages", want: &CommandDetails{CommandType: My, MyOptions: []MyOption{}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, message := ParseCommandWithOptions(tt.input, false, enabled)
			assert.Empty(t, message)
			assert.Equal(t, tt.want, got)
		})
	}
}

// `!my page` は、ほかの `!my` の項目と並べたときは別名にせず、今までどおり項目だけを解析する。
func TestParseCommandWithOptions_MyPageNextToOtherMyOptions(t *testing.T) {
	enabled := ParseOptions{MyPageEnabled: true}

	for _, input := range []string{
		"!my page min 60",
		"!my min 60 page",
		"!my page rank=on",
		"!my rank off page color 赤",
		"!my page page",
		"!my page extra",
	} {
		t.Run(input, func(t *testing.T) {
			want, wantMessage := ParseCommand(input, false)
			got, message := ParseCommandWithOptions(input, false, enabled)
			assert.Equal(t, wantMessage, message)
			assert.Equal(t, want, got)
			require.NotNil(t, got)
			assert.Equal(t, My, got.CommandType)
		})
	}

	got, _ := ParseCommandWithOptions("!my page min 60", false, enabled)
	assert.Equal(t, []MyOption{{Type: DefaultStudyMin, IntValue: 60}}, got.MyOptions)
}

// 有効にしても、既存の `!my` の項目の解析は変わらない。
func TestParseCommandWithOptions_EnabledKeepsExistingMyOptions(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	for _, input := range []string{
		"!my", "!my rank on", "!my rank=off", "!my min 60", "!my min=", "!my color 赤", "!my color=", "!my rank on min 30 color 青",
		"!my rank maybe", "!my min abc",
	} {
		t.Run(input, func(t *testing.T) {
			want, wantMessage := ParseCommand(input, false)
			got, message := ParseCommandWithOptions(input, false, ParseOptions{MyPageEnabled: true})
			assert.Equal(t, wantMessage, message)
			assert.Equal(t, want, got)
		})
	}
}

// 無効のとき（ゼロ値のオプション）は、これらの発言を今までと同じに解析する。
func TestParseCommandWithOptions_DisabledMatchesParseCommand(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	for _, input := range []string{
		"!app", "!mypage", "!page", "!my page", "!APP", "!my page min 60", "!my min 60 page", "!app please", "/app", "app", "my page",
		"!in", "!my rank on", "!info", "!117 min=30",
	} {
		for _, isMember := range []bool{false, true} {
			t.Run(input, func(t *testing.T) {
				want, wantMessage := ParseCommand(input, isMember)
				got, message := ParseCommandWithOptions(input, isMember, ParseOptions{})
				assert.Equal(t, wantMessage, message)
				assert.Equal(t, want, got)
			})
		}
	}

	for _, input := range []string{"!app", "!mypage", "!page", "!APP", "!app please"} {
		got, message := ParseCommand(input, false)
		assert.Empty(t, message)
		assert.Equal(t, &CommandDetails{CommandType: InvalidCommand}, got, input)
	}
	got, _ := ParseCommand("!my page", false)
	assert.Equal(t, &CommandDetails{CommandType: My, MyOptions: []MyOption{}}, got, "無効のとき `!my page` は従来どおり項目なしの `!my`")
}
