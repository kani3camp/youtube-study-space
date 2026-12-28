package utils

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"app.modules/core/i18n"
	i18nmsg "app.modules/core/i18n/typed"
)

func TestParseMy(t *testing.T) {
	testCases := []ParseCommandTestCase{
		{
			Name:  "終了済みのランク表示オンの設定",
			Input: "!my rank on",
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type: RetiredRank,
					},
				},
			},
		},
		{
			Name:  "終了済みのランク表示オフの設定",
			Input: "!my rank off",
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type: RetiredRank,
					},
				},
			},
		},
		{
			Name:  "終了済みのランク表示オンの設定（=あり）",
			Input: "!my rank=on",
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type: RetiredRank,
					},
				},
			},
		},
		{
			Name:  "終了済みのランク表示オフの設定（=あり）",
			Input: "!my rank=off",
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type: RetiredRank,
					},
				},
			},
		},
		{
			Name:  "オプションなしの設定",
			Input: "!my",
			Output: &CommandDetails{
				CommandType: My,
				MyOptions:   []MyOption{},
				MyHasNoArgs: true,
			},
		},
		{
			Name:  "デフォルト勉強時間設定",
			Input: "!my min 500",
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type:     DefaultStudyMin,
						IntValue: 500,
					},
				},
			},
		},
		{
			Name:  "デフォルト勉強時間設定（=あり）",
			Input: "!my min=500",
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type:     DefaultStudyMin,
						IntValue: 500,
					},
				},
			},
		},
		{
			Name:  "デフォルト勉強時間リセット",
			Input: "!my min", // リセットの意味
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type:     DefaultStudyMin,
						IntValue: 0,
					},
				},
			},
		},
		{
			Name:  "デフォルト勉強時間リセット（=あり）",
			Input: "!my min=", // リセットの意味
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type:     DefaultStudyMin,
						IntValue: 0,
					},
				},
			},
		},
		{
			Name:  "お気に入り色リセット",
			Input: "!my color", // リセットの意味
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type:        FavoriteColor,
						StringValue: "",
					},
				},
			},
		},
		{
			Name:  "お気に入り色リセット（=あり）",
			Input: "!my color=", // リセットの意味
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type:        FavoriteColor,
						StringValue: "",
					},
				},
			},
		},
		{
			Name:  "複数オプション設定",
			Input: "!my min 40 color ピンク  rank off",
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type: RetiredRank,
					},
					{
						Type:     DefaultStudyMin,
						IntValue: 40,
					},
					{
						Type:        FavoriteColor,
						StringValue: "ピンク",
					},
				},
			},
		},
		{
			Name:  "複数オプション設定（=あり）",
			Input: "!my min=40 color=ピンク  rank=off",
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type: RetiredRank,
					},
					{
						Type:     DefaultStudyMin,
						IntValue: 40,
					},
					{
						Type:        FavoriteColor,
						StringValue: "ピンク",
					},
				},
			},
		},
		{
			Name:     "非メンバーによる絵文字!my設定（無効）",
			Input:    TestEmojiMy0 + TestEmojiColor0 + "白 " + TestEmojiMin0 + "100 " + TestEmojiRankOn0,
			IsMember: false,
			Output: &CommandDetails{
				CommandType: NotCommand,
			},
		},
		{
			Name:     "非メンバーによる絵文字!my設定（無効）",
			Input:    "!my " + TestEmojiColor0 + "白 " + TestEmojiMin0 + "100 " + TestEmojiRankOn0,
			IsMember: false,
			Output: &CommandDetails{
				CommandType: My,
				MyOptions:   []MyOption{},
			},
		},

		{
			Name:     "メンバーによる!my設定",
			Input:    "!my color=白 min=200 rank=off",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type: RetiredRank,
					},
					{
						Type:     DefaultStudyMin,
						IntValue: 200,
					},
					{
						Type:        FavoriteColor,
						StringValue: "白",
					},
				},
			},
		},
		{
			Name:     "メンバーによる空の設定",
			Input:    "!my ",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: My,
				MyOptions:   []MyOption{},
				MyHasNoArgs: true,
			},
		},
		{
			Name:     "メンバーによる絵文字!my設定",
			Input:    TestEmojiMy0,
			IsMember: true,
			Output: &CommandDetails{
				CommandType: My,
				MyOptions:   []MyOption{},
				MyHasNoArgs: true,
			},
		},
		{
			Name:     "メンバーによる絵文字!my設定（ランクオン）",
			Input:    TestEmojiMy0 + TestEmojiRankOn0,
			IsMember: true,
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type: RetiredRank,
					},
				},
			},
		},
		{
			Name:     "メンバーによる絵文字!my設定（ランクオフ）",
			Input:    TestEmojiMy0 + TestEmojiRankOff0,
			IsMember: true,
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type: RetiredRank,
					},
				},
			},
		},
		{
			Name:     "メンバーによる絵文字!my設定（デフォルト作業時間）",
			Input:    TestEmojiMy0 + TestEmojiMin0 + "100",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type:     DefaultStudyMin,
						IntValue: 100,
					},
				},
			},
		},
		{
			Name:     "メンバーによる絵文字!my設定（お気に入りカラー）",
			Input:    TestEmojiMy0 + TestEmojiColor0 + "白",
			IsMember: true,
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type:        FavoriteColor,
						StringValue: "白",
					},
				},
			},
		},
		{
			Name:     "メンバーによる絵文字!my設定（複数オプション）",
			Input:    TestEmojiMy0 + TestEmojiColor0 + "白 " + TestEmojiMin0 + "100 " + TestEmojiRankOn0,
			IsMember: true,
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type: RetiredRank,
					},
					{
						Type:     DefaultStudyMin,
						IntValue: 100,
					},
					{
						Type:        FavoriteColor,
						StringValue: "白",
					},
				},
			},
		},
		{
			Name:     "絵文字コマンドの隣は空白なしも可",
			Input:    TestEmojiMy0 + TestEmojiColor0 + "白" + TestEmojiMin0 + "100" + TestEmojiRankOn0,
			IsMember: true,
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{
						Type: RetiredRank,
					},
					{
						Type:     DefaultStudyMin,
						IntValue: 100,
					},
					{
						Type:        FavoriteColor,
						StringValue: "白",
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
			if testCase.WillErr {
				assert.NotEmpty(t, message, "Expected error message but got none")
			} else {
				assert.Empty(t, message, "Expected no error message but got: %s", message)
				assert.Equal(t, testCase.Output, out, "Command details do not match")
			}
		})
	}
}

func TestParseMyResetFollowedByAnotherOption(t *testing.T) {
	testCases := []ParseCommandTestCase{
		{
			Name:  "colorリセットの後ろにmin指定",
			Input: "!my color min 60",
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{Type: DefaultStudyMin, IntValue: 60},
					{Type: FavoriteColor, StringValue: ""},
				},
			},
		},
		{
			Name:  "color=リセットの後ろにmin=指定",
			Input: "!my color= min=60",
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{Type: DefaultStudyMin, IntValue: 60},
					{Type: FavoriteColor, StringValue: ""},
				},
			},
		},
		{
			Name:  "minリセットの後ろにcolor指定",
			Input: "!my min color ピンク",
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{Type: DefaultStudyMin, IntValue: 0},
					{Type: FavoriteColor, StringValue: "ピンク"},
				},
			},
		},
		{
			Name:  "min=リセットの後ろにcolor=リセット",
			Input: "!my min= color=",
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{Type: DefaultStudyMin, IntValue: 0},
					{Type: FavoriteColor, StringValue: ""},
				},
			},
		},
		{
			Name:  "colorリセットの後ろに終了したrank指定",
			Input: "!my color rank off",
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{Type: RetiredRank},
					{Type: FavoriteColor, StringValue: ""},
				},
			},
		},
		{
			Name:  "値ありminの後ろにcolorリセット（比較用）",
			Input: "!my min 60 color",
			Output: &CommandDetails{
				CommandType: My,
				MyOptions: []MyOption{
					{Type: DefaultStudyMin, IntValue: 60},
					{Type: FavoriteColor, StringValue: ""},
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

// 指定済みの設定の名前が値の位置にあるときは、リセットとみなさない。
func TestParseMyDoesNotResetWhenOptionNameIsRepeated(t *testing.T) {
	if err := i18n.LoadLocaleFolderFS(); err != nil {
		panic(err)
	}

	_, message := ParseCommand("!my min min 60", false)
	assert.Equal(t, i18nmsg.ParseCheckOption(TimeOptionPrefix), message)

	out, message := ParseCommand("!my min 30 color min 60", false)
	assert.Empty(t, message)
	assert.Contains(t, out.MyOptions, MyOption{Type: FavoriteColor, StringValue: "min"}, "色の名前の誤りとして案内する")
}
