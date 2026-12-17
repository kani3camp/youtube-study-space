package utils

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/i18n"
)

// mapCommandTokenASCII は先頭トークン（コマンド名）の ASCII 英字だけを変換し、引数部分はそのまま残す。
func mapCommandTokenASCII(input string, convert func(index int, c byte) byte) string {
	token, rest, hasRest := strings.Cut(input, HalfWidthSpace)
	b := []byte(token)
	for i, c := range b {
		if ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') {
			b[i] = convert(i, c)
		}
	}
	if !hasRest {
		return string(b)
	}
	return string(b) + HalfWidthSpace + rest
}

func upperASCII(c byte) byte {
	if 'a' <= c && c <= 'z' {
		return c - ('a' - 'A')
	}
	return c
}

// TestParseCommandNameIsCaseInsensitive は、コマンド名の大文字・小文字だけが異なる入力が
// 小文字の入力と同じ解析結果（エラーメッセージを含む）になることを確認する。
// 管理系コマンドの権限判定は解析後の CommandType に基づくため、解析結果が同一であれば
// 大文字入力でも同じ権限制約を受ける。
func TestParseCommandNameIsCaseInsensitive(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())

	testCases := []struct {
		Name     string
		Input    string
		IsMember bool
		WillErr  bool
	}{
		{Name: "入室", Input: "!in"},
		{Name: "作業名・時間・注文付き入室", Input: "!in work=AWS CDK min=25 order=3"},
		{Name: "メンバー席入室", Input: "/in work=てすと"},
		{Name: "作業コマンド", Input: "!work 数学"},
		{Name: "メンバー席作業コマンド", Input: "/work 数学 min=30"},
		{Name: "退室", Input: "!out"},
		{Name: "情報", Input: "!info"},
		{Name: "詳細情報", Input: "!info d"},
		{Name: "マイ設定", Input: "!my rank=off min=30"},
		{Name: "変更", Input: "!change work=English min=20"},
		{Name: "座席情報", Input: "!seat"},
		{Name: "座席詳細情報", Input: "!seat d"},
		{Name: "キック", Input: "!kick 12"},
		{Name: "メンバー席キック", Input: "/kick 12"},
		{Name: "チェック", Input: "!check 14"},
		{Name: "メンバー席チェック", Input: "/check 14"},
		{Name: "ブロック", Input: "!block 15"},
		{Name: "メンバー席ブロック", Input: "/block 15"},
		{Name: "延長", Input: "!more 30"},
		{Name: "おかわり", Input: "!okawari min=30"},
		{Name: "休憩", Input: "!break min=20"},
		{Name: "休憩（rest）", Input: "!rest"},
		{Name: "休憩（chill）", Input: "!chill min=10"},
		{Name: "再開", Input: "!resume work=復習"},
		{Name: "ランク", Input: "!rank"},
		{Name: "注文", Input: "!order 22"},
		{Name: "注文キャンセル", Input: "!order -"},
		{Name: "作業名クリア", Input: "!clear"},
		{Name: "作業名クリア（短縮形）", Input: "!clr"},
		{Name: "全角！の退室", Input: "！out"},
		{Name: "全角／のキック", Input: "／kick 12"},
		{Name: "絵文字オプション付き入室", Input: "!in " + TestEmojiWork0 + "AWS", IsMember: true},
		{Name: "本文なしの通報（エラー）", Input: "!report", WillErr: true},
		{Name: "時間キーなしの休憩", Input: "!break 20"},
		{Name: "時間キーなしの休憩（別名）", Input: "!rest 20"},
		{Name: "時間が重複する休憩（エラー）", Input: "!break 20 30", WillErr: true},
	}

	variants := []struct {
		Name    string
		Convert func(index int, c byte) byte
	}{
		{Name: "大文字", Convert: func(_ int, c byte) byte { return upperASCII(c) }},
		{Name: "大文字小文字混在", Convert: func(i int, c byte) byte {
			if i%2 == 1 {
				return upperASCII(c)
			}
			return c
		}},
	}

	for _, testCase := range testCases {
		wantOut, wantMessage := ParseCommand(testCase.Input, testCase.IsMember)
		t.Run(testCase.Name+"/小文字/"+testCase.Input, func(t *testing.T) {
			if testCase.WillErr {
				assert.NotEmpty(t, wantMessage)
				return
			}
			require.Empty(t, wantMessage)
			require.NotNil(t, wantOut)
			assert.NotContains(t, []CommandType{NotCommand, InvalidCommand}, wantOut.CommandType)
		})
		for _, variant := range variants {
			input := mapCommandTokenASCII(testCase.Input, variant.Convert)
			t.Run(testCase.Name+"/"+variant.Name+"/"+input, func(t *testing.T) {
				require.NotEqual(t, testCase.Input, input, "test input must differ from the lowercase form")
				out, message := ParseCommand(input, testCase.IsMember)
				assert.Equal(t, wantMessage, message)
				assert.Equal(t, wantOut, out)
			})
		}
	}
}

func TestParseCommandNameCaseInsensitiveDetails(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())

	testCases := []ParseCommandTestCase{
		{
			Name:  "大文字コマンドでも作業名の表記を保つ",
			Input: "!IN work=AWS CDK min=25",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet:    true,
						IsDurationMinSet: true,
						WorkName:         "AWS CDK",
						DurationMin:      25,
					},
				},
			},
		},
		{
			Name:  "大文字の通報は入力どおりの全文を本文にする",
			Input: "!REPORT API Error",
			Output: &CommandDetails{
				CommandType: Report,
				ReportOption: ReportOption{
					Message: "!REPORT API Error",
				},
			},
		},
		{
			Name:  "!の後に空白がある大文字コマンドでも引数を切り出す",
			Input: "! IN work=AWS",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet: true,
						WorkName:      "AWS",
					},
				},
			},
		},
		{
			Name:  "オプションキーと同じ英単語で始まる作業名を保つ",
			Input: "!IN Work report",
			Output: &CommandDetails{
				CommandType: In,
				InOption: InOption{
					MinWorkOrderOption: &MinWorkOrderOption{
						IsWorkNameSet: true,
						WorkName:      "Work report",
					},
				},
			},
		},
		{
			// オプション名は自由入力の作業名と区切りなしで並ぶため、大文字・小文字を区別しないと
			// 作業名中の英単語（Work / Min / Order など）をオプションと取り違える。
			// そのためオプション名は小文字のみ認識する（作業名との境界規則は #1732 で再設計する）。
			Name:  "オプションは小文字のみ認識する",
			Input: "!INFO D",
			Output: &CommandDetails{
				CommandType: Info,
				InfoOption: InfoOption{
					ShowDetails: false,
				},
			},
		},
		{
			Name:  "!の後に空白がある大文字コマンド",
			Input: "! CLEAR",
			Output: &CommandDetails{
				CommandType: Clear,
			},
		},
		{
			Name:  "大文字の不明なコマンド",
			Input: "!UNKNOWN",
			Output: &CommandDetails{
				CommandType: InvalidCommand,
			},
		},
		{
			Name:  "Kelvin記号（U+212A）はKとして扱わない",
			Input: "!Kick 12",
			Output: &CommandDetails{
				CommandType: InvalidCommand,
			},
		},
		{
			Name:  "ロングS（U+017F）はsとして扱わない",
			Input: "!ſeat",
			Output: &CommandDetails{
				CommandType: InvalidCommand,
			},
		},
		{
			Name:  "全角英字のコマンド名は認識しない",
			Input: "!ＩＮ",
			Output: &CommandDetails{
				CommandType: InvalidCommand,
			},
		},
		{
			Name:  "メンバー用プレフィックスにない大文字コマンド",
			Input: "/OUT",
			Output: &CommandDetails{
				CommandType: InvalidCommand,
			},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.Name, func(t *testing.T) {
			out, message := ParseCommand(testCase.Input, testCase.IsMember)
			assert.Empty(t, message)
			assert.Equal(t, testCase.Output, out)
		})
	}
}
