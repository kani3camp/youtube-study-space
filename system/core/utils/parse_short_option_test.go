package utils

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/i18n"
	i18nmsg "app.modules/core/i18n/typed"
)

// assertSameCommand は、2つの書き方がどちらも読めて、同じ結果になることを、メンバーかどうかの両方で確かめる。
func assertSameCommand(t *testing.T, want, input string) {
	t.Helper()
	expected, message := ParseCommand(want, false)
	require.Empty(t, message, want)
	for _, isMember := range []bool{false, true} {
		got, message := ParseCommand(input, isMember)
		assert.Empty(t, message, "%q member=%v", input, isMember)
		assert.Equal(t, expected, got, "%q member=%v", input, isMember)
	}
}

func TestParseCommand_ShortFormIsSameAsLongForm(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	for input, want := range map[string]string{
		"!w 数学":           "!work 数学",
		"!W 数学 m 30 o 3":  "!work 数学 min 30 order 3",
		"!w":              "!work",
		"/w 数学":           "/work 数学",
		"!change w":       "!change work",
		"!change m 30 w":  "!change min 30 work",
		"!in w":           "!in work",
		"!12 w":           "!12 work",
		"!resume w":       "!resume work",
		"!order=3":        "!order 3",
		"！ORDER＝3":        "!order 3",
		"!order=-":        "!order -",
		"!in 数学 o-3":      "!in 数学 order 3",
		"!in 数学 o=3":      "!in 数学 order 3",
		"!in 数学 m +30":    "!in 数学 min 30",
		"!in study o 3 m": "!in study order 3 min",
		"！　ORDER＝3":       "!order 3",
		"! order=3":       "!order 3",
		"! Order=3":       "!order 3",
	} {
		assertSameCommand(t, want, input)
	}

	got, _ := ParseCommand("!change w", false)
	assert.Equal(t, MinWorkOrderOption{IsWorkNameSet: true}, got.ChangeOption)
	got, _ = ParseCommand("!w 数学", false)
	assert.Equal(t, In, got.CommandType)
	got, _ = ParseCommand("!order=3", false)
	assert.Equal(t, OrderOption{IntValue: 3}, got.OrderOption)
}

// 後ろが数字でない時間・注文の語は、書いたとおりの作業名の語になる。
func TestParseCommand_OptionNameWithoutNumberIsWorkName(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	for args, want := range map[string]MinWorkOrderOption{
		"study in order to pass":      {IsWorkNameSet: true, WorkName: "study in order to pass"},
		"order to pass":               {IsWorkNameSet: true, WorkName: "order to pass"},
		"I m tired":                   {IsWorkNameSet: true, WorkName: "I m tired"},
		"数学 min abc":                  {IsWorkNameSet: true, WorkName: "数学 min abc"},
		"5 o clock":                   {IsWorkNameSet: true, WorkName: "5 o clock"},
		"work=study in order to pass": {IsWorkNameSet: true, WorkName: "study in order to pass"},
		"work study in order to pass": {IsWorkNameSet: true, WorkName: "study in order to pass"},
		"w study in order to pass":    {IsWorkNameSet: true, WorkName: "study in order to pass"},
		"w-I m tired":                 {IsWorkNameSet: true, WorkName: "I m tired"},
		"w=order to pass o 3":         {IsWorkNameSet: true, WorkName: "order to pass", IsOrderSet: true, OrderNum: 3},
		"m 30 w=5 o clock":            {IsWorkNameSet: true, WorkName: "5 o clock", IsDurationMinSet: true, DurationMin: 30},
		"work=数学 min 30":              {IsWorkNameSet: true, WorkName: "数学", IsDurationMinSet: true, DurationMin: 30},
		"work-m to n":                 {IsWorkNameSet: true, WorkName: "m to n"},
		"work=order 3":                {IsWorkNameSet: true, IsOrderSet: true, OrderNum: 3},
		"work=数学 order":               {IsWorkNameSet: true, WorkName: "数学 order"},
		"team work in order to win":   {IsWorkNameSet: true, WorkName: "team work in order to win"},
		"m m 30":                      {IsWorkNameSet: true, WorkName: "m", IsDurationMinSet: true, DurationMin: 30},
		"min order 3":                 {IsWorkNameSet: true, WorkName: "min", IsOrderSet: true, OrderNum: 3},
		"m 30 in order to pass o 3":   {IsWorkNameSet: true, WorkName: "in order to pass", IsDurationMinSet: true, DurationMin: 30, IsOrderSet: true, OrderNum: 3},
		"order 3 in order to pass":    {IsWorkNameSet: true, WorkName: "in order to pass", IsOrderSet: true, OrderNum: 3},
		"study order 3 in the order":  {IsWorkNameSet: true, WorkName: "study", IsOrderSet: true, OrderNum: 3},
		"order　of　magnitude　min＝30":   {IsWorkNameSet: true, WorkName: "order of magnitude", IsDurationMinSet: true, DurationMin: 30},
		"数学 order":                    {IsWorkNameSet: true, WorkName: "数学 order"},
		"order":                       {IsWorkNameSet: true, WorkName: "order"},
		"min":                         {IsWorkNameSet: true, WorkName: "min"},
		"o":                           {IsWorkNameSet: true, WorkName: "o"},
		"w=min":                       {IsWorkNameSet: true, WorkName: "min"},
		"30 min":                      {IsWorkNameSet: true, WorkName: "30 min"},
		"数学 order=":                   {IsWorkNameSet: true, WorkName: "数学"},
		"数学 min=":                     {IsWorkNameSet: true, WorkName: "数学"},
		"数学 o-":                       {IsWorkNameSet: true, WorkName: "数学"},
		"数学 min":                      {IsWorkNameSet: true, WorkName: "数学 min"},
		"数学 o":                        {IsWorkNameSet: true, WorkName: "数学 o"},
		"m":                           {IsWorkNameSet: true, WorkName: "m"},
		"数学 w":                        {IsWorkNameSet: true, WorkName: "数学 w"},
		"w w":                         {IsWorkNameSet: true, WorkName: "w"},
		"work=数学 order 3":             {IsWorkNameSet: true, WorkName: "数学", IsOrderSet: true, OrderNum: 3},
		"order=3 order=abc":           {IsWorkNameSet: true, WorkName: "order abc", IsOrderSet: true, OrderNum: 3},
		"study in order to pass o=３0": {},
	} {
		for _, command := range []string{"!in ", "/in ", "!IN ", "! in ", "!work ", "!w ", "/w ", "!12 ", "!change "} {
			for _, isMember := range []bool{false, true} {
				got, message := ParseCommand(command+args, isMember)
				if want == (MinWorkOrderOption{}) {
					assert.Equal(t, i18nmsg.ParseCheckOption(OrderOptionPrefix), message, command+args)
					continue
				}
				if !assert.Empty(t, message, command+args) {
					continue
				}
				options := &got.ChangeOption
				if got.CommandType == In {
					options = got.InOption.MinWorkOrderOption
				}
				assert.Equal(t, &want, options, "%q member=%v", command+args, isMember)
			}
		}
	}
}

// オプションのつもりで書いたと分かる誤りは、作業名にせず案内する。
func TestParseCommand_InvalidOptionValueKeepsGuidance(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	checkMin := i18nmsg.ParseCheckOption(TimeOptionPrefix)
	checkOrder := i18nmsg.ParseCheckOption(OrderOptionPrefix)
	for input, want := range map[string]string{
		"!in 数学 m=abc":                    checkMin,
		"!in 数学 min= abc":                 checkMin,
		"!in 数学 min =abc":                 checkMin,
		"!in 数学 min 30分":                  checkMin,
		"!12 数学 m ３０":                     checkMin,
		"!in 数学 min 1h":                   checkMin,
		"!in 数学 min- abc":                 checkMin,
		"!in 数学 order=abc":                checkOrder,
		"!in 数学 order ３":                  checkOrder,
		"!in 数学 o 3番":                     checkOrder,
		"!change order -":                 checkOrder,
		"!in work=study order=abc":        checkOrder,
		"!in w=数学 m ３０":                   checkMin,
		"!change work 数学 o 3番":            checkOrder,
		"!my m abc":                       checkMin,
		"!break m abc":                    checkMin,
		"!more m abc":                     i18nmsg.ParseInvalidOption(),
		"!order=abc":                      i18nmsg.ParseInvalidOption(),
		"!order=":                         i18nmsg.ParseInvalidOption(),
		"!order ３":                        i18nmsg.ParseInvalidOption(),
		"!in 数学 " + TestEmojiMin0 + "abc": checkMin,
	} {
		_, message := ParseCommand(input, true)
		assert.Equal(t, want, message, input)
	}
}

func TestParseCommand_ShortFormDoesNotChangeOtherCommands(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	for input, want := range map[string]string{
		"!my m color ピンク": "!my min color ピンク",
		"!my m on":        "!my min on",
		"!more m 30":      "!more min 30",
		"!break m 10":     "!break min 10",
	} {
		assertSameCommand(t, want, input)
	}
	for _, input := range []string{"!o 3", "!m 30", "!w=数学", "!work=数学", "/order=3", "!order-3"} {
		got, _ := ParseCommand(input, false)
		assert.Equal(t, InvalidCommand, got.CommandType, input)
	}
	got, _ := ParseCommand("!report o 3 in order to w", false)
	assert.Equal(t, "!report o 3 in order to w", got.ReportOption.Message)
}

// 内部の印は、整形した発言のログに出さない。
func TestParseCommand_LogDoesNotContainWorkNameMark(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	_, message := ParseCommand("!in study in order to pass", false)
	assert.Empty(t, message)
	assert.Contains(t, logs.String(), `fullString="!in study in order to pass"`)
}
