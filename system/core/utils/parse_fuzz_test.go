package utils

import (
	"io"
	"log/slog"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/i18n"
)

var seatNumberTokenRegex = regexp.MustCompile(`^[!/][0-9]+$`)

// 発言の読み取りで、どんな文でも守られる決まりを確かめる。
func FuzzParseCommand(f *testing.F) {
	require.NoError(f, i18n.LoadLocaleFolderFS())
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	f.Cleanup(func() { slog.SetDefault(previous) })
	for _, seed := range []string{
		"", "!", "おはよう! in", "in 117", "!in 数学 min=60 order=3", "！in　w＝英語　m＝30", "!54数学", "／３ w-공부", "!-5", "!out",
		"!in min 99999999999999999999", "!break 10 20", "!my color=白 m", "!report め w せ", "!in study in order to m w", "!order=3", "!in \u202eשלום\u200b👨‍👩‍👧‍👦 か\u3099", "!in\tm=5\nw=a",
		TestEmojiIn0 + TestEmoji360Min0, "やあ" + TestEmojiOut0, ":_name:", "!in \xff\x00",
	} {
		f.Add(seed)
	}
	fullWidth := strings.NewReplacer(" ", "　", "=", "＝")

	f.Fuzz(func(t *testing.T, input string) {
		got, message := ParseCommand(input, false)
		require.Equal(t, got == nil, message != "", "結果か案内のどちらか一方だけを返す")
		wide, wideMessage := ParseCommand(fullWidth.Replace(input), false)
		if got == nil || got.CommandType != Report {
			assert.Equal(t, got, wide, "空白と = は全角でも同じ")
			assert.Equal(t, message, wideMessage)
		}
		member, memberMessage := ParseCommand(input, true)
		if !strings.Contains(input, EmojiCommandPrefix) {
			assert.Equal(t, got, member, "絵文字コマンドがなければメンバーでも同じ")
			assert.Equal(t, message, memberMessage)
		}
		if got == nil {
			return
		}
		formatted := FormatStringToParse(input)
		if !strings.HasPrefix(formatted, CommandPrefix) && !strings.HasPrefix(formatted, MemberCommandPrefix) {
			assert.Equal(t, NotCommand, got.CommandType, "! と / で始まらない発言は実行しない")
			return
		}
		token, _, _ := strings.Cut(formatted, HalfWidthSpace)
		if got.CommandType == Out {
			assert.Equal(t, OutCommand, toLowerASCII(token))
		}
		if got.CommandType == In && got.InOption.IsSeatIDSet && got.InOption.SeatID >= 0 {
			assert.Regexp(t, seatNumberTokenRegex, token, "席番号は数字だけ")
		}
	})
}

func TestParseCommand_ReportKeepsMessageAsWritten(t *testing.T) {
	for input, want := range map[string]string{
		"！report　5 m 先で w=1 と o-chem":         "!report 5 m 先で w=1 と o-chem",
		"！\u0085RePoRt\u2003👩\u200d🔬 w＝1 !in": "!RePoRt 👩\u200d🔬 w＝1 !in",
		"!report:_commandIn0: 本文":             "!report :_commandIn0: 本文",
	} {
		got, _ := ParseCommand(input, true)
		assert.Equal(t, want, got.ReportOption.Message, "%q", input)
	}
}

func TestParseCommand_SignedNumberIsNotSeatNumber(t *testing.T) {
	for _, input := range []string{"!+1", "/+5", "!-0", "!+1 わかる"} {
		got, _ := ParseCommand(input, false)
		assert.Equal(t, InvalidCommand, got.CommandType, input)
	}
	// 負の数には、席番号として使えないことを案内する。
	for input, want := range map[string]int{"!-1": -1, "!-01": -1} {
		got, _ := ParseCommand(input, false)
		assert.Equal(t, In, got.CommandType, input)
		assert.Equal(t, want, got.InOption.SeatID, input)
	}
}

func TestParseCommand_OptionsAreSameForMembersAndAnyWhitespace(t *testing.T) {
	for input, want := range map[string]string{"!in w w x": "!in w=w x", "!in\tm=30": "!in m=30", "!in\u00a0w=a": "!in w=a"} {
		for _, isMember := range []bool{false, true} {
			got, _ := ParseCommand(input, isMember)
			expected, _ := ParseCommand(want, false)
			assert.Equal(t, expected, got, "%q member=%v", input, isMember)
		}
	}
}
