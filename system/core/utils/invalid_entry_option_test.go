package utils

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/i18n"
	i18nmsg "app.modules/core/i18n/typed"
)

// 読めなかったオプションは、ParseCommand が返す案内と同じものになる。
func TestInvalidEntryOption(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	for _, tc := range []struct {
		message  string
		isMember bool
		want     string
	}{
		{message: "!in 数学 min=abc", want: TimeOptionPrefix},
		{message: "！in　数学　m＝６０", want: TimeOptionPrefix},
		{message: "!IN 数学 o=x min=y", want: OrderOptionPrefix},
		{message: "/in order=abc", isMember: true, want: OrderOptionPrefix},
		{message: "!54 min=abc", want: TimeOptionPrefix},
		{message: "!54数学 min=abc", want: TimeOptionPrefix},
		{message: "!work 数学 min=abc", want: TimeOptionPrefix},
		{message: "!w 数学 min=abc", want: TimeOptionPrefix},
		{message: "/w 数学 min=abc", isMember: true, want: TimeOptionPrefix},
		{message: TestEmojiIn0 + " 数学 min=abc", isMember: true, want: TimeOptionPrefix},
	} {
		t.Run(tc.message, func(t *testing.T) {
			assert.Equal(t, tc.want, InvalidEntryOption(tc.message, tc.isMember))
			details, message := ParseCommand(tc.message, tc.isMember)
			assert.Nil(t, details)
			assert.Equal(t, i18nmsg.ParseCheckOption(tc.want), message)
		})
	}

	for _, message := range []string{"", "こんにちは min=abc", "!in", "!in 数学 min 60", "!in 数学 min abc", "!54", "!change 数学 min=abc", "!my min=abc", "!more min=abc", "!break min=abc", "!30分 min=abc", "!unknown min=abc"} {
		t.Run("入室の値の誤りではない "+message, func(t *testing.T) {
			assert.Empty(t, InvalidEntryOption(message, false))
		})
	}
}
