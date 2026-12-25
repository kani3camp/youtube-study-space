package utils

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"app.modules/core/i18n"
	i18nmsg "app.modules/core/i18n/typed"
)

func TestParseIn(t *testing.T) {
	testCases := []ParseCommandTestCase{
		{
			Name:  "基本的な入室",
			Input: "!in",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    false,
						IsDurationMinSet: false,
					},
				},
			},
		},
		{
			Name:  "文頭にスペースがある場合",
			Input: " !in",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    false,
						IsDurationMinSet: false,
					},
				},
			},
		},
		{
			Name:  "文頭に全角スペースがある場合",
			Input: "　!in",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    false,
						IsDurationMinSet: false,
					},
				},
			},
		},
		{
			Name:  "!の隣に空白",
			Input: "! in",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    false,
						IsDurationMinSet: false,
					},
				},
			},
		},
		{
			Name:  "全角の！も対応",
			Input: "！in",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    false,
						IsDurationMinSet: false,
					},
				},
			},
		},
		{
			Name:  "従来のオプション指定（work-,min-）",
			Input: "!in min-30 work-テスト",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "テスト",
						DurationMin:      30,
					},
				},
			},
		},
		{
			Name:  "作業名と時間指定と注文付き入室",
			Input: "!in work てすと min 50 order 3",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						IsOrderSet:       true,
						WorkName:         "てすと",
						DurationMin:      50,
						OrderNum:         3,
					},
				},
			},
		},
		{
			Name:  "作業名と時間指定と注文付き入室（=付き）",
			Input: "!in work=てすと min=50 order=3",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						IsOrderSet:       true,
						WorkName:         "てすと",
						DurationMin:      50,
						OrderNum:         3,
					},
				},
			},
		},
		{
			Name:  "全角スペース付き入室",
			Input: "!in　work=全角すぺーす　min=50",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "全角すぺーす",
						DurationMin:      50,
					},
				},
			},
		},
		{
			Name:  "時間指定が先の入室",
			Input: "!in min 60 work わーく",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "わーく",
						DurationMin:      60,
					},
				},
			},
		},
		{
			Name:  "短い作業名付き入室",
			Input: "!in min 60 work w",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "w",
						DurationMin:      60,
					},
				},
			},
		},
		{
			Name:  "メニュー注文付き入室",
			Input: "!in order 3",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsOrderSet: true,
						OrderNum:   3,
					},
				},
			},
		},
		{
			Name:  "メニュー注文つき（短縮形）",
			Input: "!in o 3",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsOrderSet: true,
						OrderNum:   3,
					},
				},
			},
		},
		{
			Name:  "work=なしで作業名指定可能",
			Input: "!in テスト",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: false,
						WorkName:         "テスト",
					},
				},
			},
		},
		{
			Name:  "work=なしで時間指定 時間指定あり",
			Input: "!in テスト min 60",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "テスト",
						DurationMin:      60,
					},
				},
			},
		},
		{
			Name:  "席番号0指定の入室",
			Input: "!0",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: true,
					SeatID:      0,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    false,
						IsDurationMinSet: false,
					},
				},
			},
		},
		{
			Name:  "全角の！による席番号0入室",
			Input: "！0",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: true,
					SeatID:      0,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    false,
						IsDurationMinSet: false,
					},
				},
			},
		},
		{
			Name:  "席番号0と作業名と時間指定付き入室",
			Input: "!0  min 180 work work",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: true,
					SeatID:      0,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "work",
						DurationMin:      180,
					},
				},
			},
		},
		{
			Name:  "席番号1と作業名と時間指定付き入室",
			Input: "!1 work work min 35",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: true,
					SeatID:      1,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "work",
						DurationMin:      35,
					},
				},
			},
		},
		{
			Name:  "席番号300と短縮形作業名指定付き入室",
			Input: "!300 w ｙ",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: true,
					SeatID:      300,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: false,
						WorkName:         "ｙ",
					},
				},
			},
		},
		{
			Name:  "オプションは全角の＝も対応",
			Input: "!300 w＝全角イコール m＝165",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: true,
					SeatID:      300,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "全角イコール",
						DurationMin:      165,
					},
				},
			},
		},
		{
			Name:  "work=なしで作業名指定 オプション順不同",
			Input: "!in m 165 テスト",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "テスト",
						DurationMin:      165,
					},
				},
			},
		},
		{
			Name:  "一番左の作業内容を優先",
			Input: "!in テスト m 165 w=work",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "テスト",
						DurationMin:      165,
					},
				},
			},
		},
		{
			Name:  "作業内容に!が含まれる場合",
			Input: "!in がんばる! min 90",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "がんばる!",
						DurationMin:      90,
					},
				},
			},
		},
		{
			Name:  "全角の／によるメンバー入室",
			Input: "／in",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsMemberSeat:       true,
					MinWorkOrderOption: &MinWorkOrderOption{},
				},
			},
		},
		{
			Name:  "メンバー席番号1と作業名と時間指定付き入室",
			Input: "/1 work work min 35",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: true,
					SeatID:      1,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "work",
						DurationMin:      35,
					},
					IsMemberSeat: true,
				},
			},
		},
		{
			Name:  "メンバー席番号0指定の入室",
			Input: "/0",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: true,
					SeatID:      0,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    false,
						IsDurationMinSet: false,
					},
					IsMemberSeat: true,
				},
			},
		},
		{
			Name:  "work=なしで作業名指定可能 オプション順不同",
			Input: "/1 てすと m 165",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: true,
					SeatID:      1,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "てすと",
						DurationMin:      165,
					},
					IsMemberSeat: true,
				},
			},
		},
		{
			Name:  "全角の／によるメンバー席番号1入室",
			Input: "／1",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: true,
					SeatID:      1,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    false,
						IsDurationMinSet: false,
					},
					IsMemberSeat: true,
				},
			},
		},

		{
			Name:     "絵文字コマンド入室",
			Input:    TestEmojiIn0,
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet:        false,
					MinWorkOrderOption: &MinWorkOrderOption{},
				},
			},
		},
		{
			Name:     "絵文字コマンド入室 作業名指定",
			Input:    TestEmojiIn1 + TestEmojiWork0 + "dev",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet:        false,
					MinWorkOrderOption: &MinWorkOrderOption{IsWorkNameSet: true, WorkName: "dev"},
				},
			},
		},
		{
			Name:     "絵文字コマンド入室 席番号0指定",
			Input:    TestEmojiInZero0,
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet:        true,
					SeatID:             0,
					MinWorkOrderOption: &MinWorkOrderOption{},
				},
			},
		},
		{
			Name:     "絵文字コマンド入室 作業名指定",
			Input:    "!in " + TestEmojiWork0 + "dev",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: false,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet: true,
						WorkName:      "dev",
					},
				},
			},
		},
		{
			Name:     "絵文字コマンド入室 絵文字作業名と絵文字時間指定",
			Input:    "!in" + TestEmojiWork0 + " " + TestEmojiMin0 + "111",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						WorkName:         "",
						IsDurationMinSet: true,
						DurationMin:      111,
					},
				},
			},
		},
		{
			Name:     "絵文字コマンド入室 絵文字作業名と絵文字時間指定",
			Input:    "!in" + TestEmojiWork0 + "わーく" + TestEmojiMin0 + "111",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						WorkName:         "わーく",
						IsDurationMinSet: true,
						DurationMin:      111,
					},
				},
			},
		},
		{
			Name:     "絵文字コマンドの隣は空白なしも可",
			Input:    "!in" + TestEmojiWork0 + "work test",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet: true,
						WorkName:      "work test",
					},
				},
			},
		},
		{
			Name:     "絵文字コマンドの隣は空白なしも可（作業名リセット）",
			Input:    "!in" + TestEmojiWork0 + TestEmojiMin0 + "111",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						WorkName:         "",
						IsDurationMinSet: true,
						DurationMin:      111,
					},
				},
			},
		},
		{
			Name:     "絵文字コマンド入室と360分時間指定",
			Input:    TestEmojiIn0 + TestEmoji360Min0,
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsDurationMinSet: true,
						DurationMin:      360,
					},
				},
			},
		},
		{
			Name:     "絵文字コマンド入室 時間指定は空白あってもOK",
			Input:    TestEmojiIn0 + TestEmojiMin0 + "  450",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsDurationMinSet: true,
						DurationMin:      450,
					},
				},
			},
		},
		{
			Name:     "絵文字コマンドの隣は空白なしも可",
			Input:    TestEmojiIn0 + TestEmojiMin0 + "300" + TestEmojiWork0 + "w",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "w",
						DurationMin:      300,
					},
				},
			},
		},
		{
			Name:     "席番号0と作業名（ハイフン区切り）",
			Input:    "!0 w-英単語",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet: true,
					SeatID:      0,
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet: true,
						WorkName:      "英単語",
					},
				},
			},
		},
		{
			Name:     "メンバー用絵文字コマンド入室",
			Input:    TestEmojiMemberIn0,
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{},
					IsMemberSeat:       true,
				},
			},
		},
		{
			Name:     "メンバー用絵文字コマンド入室 席番号0指定",
			Input:    TestEmojiMemberInZero0,
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					IsSeatIDSet:        true,
					SeatID:             0,
					MinWorkOrderOption: &MinWorkOrderOption{},
					IsMemberSeat:       true,
				},
			},
		},
		{
			Name:     "メンバー用絵文字コマンド入室 作業名指定",
			Input:    TestEmojiMemberIn0 + TestEmojiWork0 + "dev",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet: true,
						WorkName:      "dev",
					},
					IsMemberSeat: true,
				},
			},
		},
		{
			Name:     "メンバー用絵文字コマンド入室 時間指定",
			Input:    TestEmojiMemberIn0 + TestEmojiMin0 + "90",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsDurationMinSet: true,
						DurationMin:      90,
					},
					IsMemberSeat: true,
				},
			},
		},
		{
			Name:     "メンバー用絵文字コマンド入室 作業名時間指定 空白なし",
			Input:    TestEmojiMemberIn0 + TestEmojiWork0 + "task" + TestEmojiMin0 + "120",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "task",
						DurationMin:      120,
					},
					IsMemberSeat: true,
				},
			},
		},
		{
			Name:     "非メンバーによるメンバー用絵文字入室（無効）",
			Input:    TestEmojiMemberIn0,
			IsMember: false,
			Output: &CommandDetails{
				CommandType: NotCommand,
			},
		},
		{
			Name:     "非メンバーによるメンバー用絵文字席番号0入室（無効）",
			Input:    TestEmojiMemberInZero0,
			IsMember: false,
			Output: &CommandDetails{
				CommandType: NotCommand,
			},
		},
	}

	if err := i18n.LoadLocaleFolderFS(); err != nil {
		panic(err)
	}

	for _, testCase := range testCases {
		t.Run(testCase.Name, func(t *testing.T) {
			out, message := ParseCommand(testCase.Input, testCase.IsMember)
			if testCase.WillErr {
				assert.NotEmpty(t, message, "Expected error message but got none")
			} else {
				assert.Empty(t, message, "Expected no error message but got: %s", message)
				assert.Equal(t, testCase.Output, out, "Command details do not match")
			}
		})
	}
}

func TestParseInWorkNameWithHyphenatedOptionPrefix(t *testing.T) {
	testCases := []ParseCommandTestCase{
		{
			Name:  "o-で始まる作業名",
			Input: "!in o-level math",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet: true,
						WorkName:      "o-level math",
					},
				},
			},
		},
		{
			Name:  "work指定つきでo-で始まる作業名",
			Input: "!in work o-level math",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet: true,
						WorkName:      "o-level math",
					},
				},
			},
		},
		{
			Name:  "min-で始まる作業名",
			Input: "!in min-max法",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet: true,
						WorkName:      "min-max法",
					},
				},
			},
		},
		{
			Name:  "m-で始まる作業名",
			Input: "!in m-1の練習",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet: true,
						WorkName:      "m-1の練習",
					},
				},
			},
		},
		{
			Name:  "大文字O-で始まる作業名（比較用）",
			Input: "!in O-level math",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet: true,
						WorkName:      "O-level math",
					},
				},
			},
		},
		{
			Name:  "従来のハイフン付きオプション（min-30 order-3）は維持",
			Input: "!in min-30 order-3",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsDurationMinSet: true,
						DurationMin:      30,
						IsOrderSet:       true,
						OrderNum:         3,
					},
				},
			},
		},
		{
			Name:  "従来のハイフン後に空白があるオプション（min- 30 order- +3）は維持",
			Input: "!in min- 30 order- +3",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsDurationMinSet: true,
						DurationMin:      30,
						IsOrderSet:       true,
						OrderNum:         3,
					},
				},
			},
		},
	}

	if err := i18n.LoadLocaleFolderFS(); err != nil {
		panic(err)
	}

	for _, testCase := range testCases {
		t.Run(testCase.Name, func(t *testing.T) {
			out, message := ParseCommand(testCase.Input, testCase.IsMember)
			assert.Empty(t, message, "Expected no error message but got: %s", message)
			assert.Equal(t, testCase.Output, out, "Command details do not match")
		})
	}
}

// `-` の後ろが数字か空白のオプションと、`=` で書いたオプションの値の誤りの案内は、作業名として読まない。
func TestParseInHyphenOptionKeepsMeaning(t *testing.T) {
	if err := i18n.LoadLocaleFolderFS(); err != nil {
		panic(err)
	}

	for input, want := range map[string]MinWorkOrderOption{
		"!in o-3":               {IsOrderSet: true, OrderNum: 3},
		"!in m-30 数学":           {IsDurationMinSet: true, DurationMin: 30, IsWorkNameSet: true, WorkName: "数学"},
		"!in order- 3":          {IsOrderSet: true, OrderNum: 3},
		"!in 数学　min-30　o-+3":    {IsDurationMinSet: true, DurationMin: 30, IsOrderSet: true, OrderNum: 3, IsWorkNameSet: true, WorkName: "数学"},
		"!in w-o-level m-30":    {IsDurationMinSet: true, DurationMin: 30, IsWorkNameSet: true, WorkName: "o-level"},
		"!in min-":              {},
		"!in order-made min=30": {IsDurationMinSet: true, DurationMin: 30, IsWorkNameSet: true, WorkName: "order-made"},
	} {
		t.Run(input, func(t *testing.T) {
			out, message := ParseCommand(input, false)
			assert.Empty(t, message)
			assert.Equal(t, &want, out.InOption.MinWorkOrderOption)
		})
	}

	for input, want := range map[string]string{
		"!in m=abc":   i18nmsg.ParseCheckOption(TimeOptionPrefix),
		"!in o=abc":   i18nmsg.ParseCheckOption(OrderOptionPrefix),
		"!in m-６０":    i18nmsg.ParseCheckOption(TimeOptionPrefix),
		"!in min-60分": i18nmsg.ParseCheckOption(TimeOptionPrefix),
	} {
		t.Run(input, func(t *testing.T) {
			_, message := ParseCommand(input, false)
			assert.Equal(t, want, message)
		})
	}
}

// `-` でつないだ on と off も、いつもの作業時間の取り消しとして読む。
func TestParseMyResetsStudyMinWithHyphenatedOnOff(t *testing.T) {
	for input, want := range map[string]string{
		"!my min-off":           "!my min off",
		"!my m-on":              "!my min on",
		"!my min-off color ピンク": "!my min off color ピンク",
	} {
		got, message := ParseCommand(input, false)
		assert.Empty(t, message, input)
		expected, _ := ParseCommand(want, false)
		assert.NotEmpty(t, expected.MyOptions, input)
		assert.Equal(t, expected, got, input)
	}
}
