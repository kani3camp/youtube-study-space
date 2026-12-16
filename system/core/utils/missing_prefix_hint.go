package utils

import (
	"strconv"
	"strings"
)

// MissingPrefixHintKind は、プレフィックスを付け忘れたコマンドらしい発言への案内の種類。
type MissingPrefixHintKind uint

const (
	// MissingPrefixHintNone は案内の対象ではないことを表す。
	MissingPrefixHintNone MissingPrefixHintKind = iota
	// MissingPrefixHintAddPrefix は、「!」から始まる正しい書き方（MissingPrefixHint.Example）を案内する。
	MissingPrefixHintAddPrefix
	// MissingPrefixHintSeatOrAnySeat は、`in <席番号>` の発言に対して、
	// 席を選ぶなら「!<席番号>」、席をおまかせにするなら「!in」と案内する。
	MissingPrefixHintSeatOrAnySeat
)

// MissingPrefixHint は DetectMissingPrefixHint の判定結果。
type MissingPrefixHint struct {
	Kind MissingPrefixHintKind
	// Example は MissingPrefixHintAddPrefix のときのそのまま実行できる書き方（例: `!seat`、`!more 30`、`!break min=30`）。
	Example string
	// SeatID は MissingPrefixHintSeatOrAnySeat のときの席番号。
	SeatID int
}

// missingPrefixHintMaxDigits は案内の対象にする数字の最大桁数。
// `in 2026` のような年や数量らしい数字を対象から外す。
const missingPrefixHintMaxDigits = 3

// missingPrefixTypoCommands は、`!` を `i` と打ち間違えた形（`i` + コマンド名）で案内する、一般利用者向けのコマンド名。
//
// 次のものは、`i` + コマンド名が実在の語・製品名・略語として単独で発言されうるため含めない。
//   - my（imy: "I miss you" の略）
//   - work（iwork: Apple の製品名）
//   - order, rest, chill（普通の語に見えるうえ、別名を持つコマンドで案内の価値が低い）
//   - more（iMore: Apple 系のニュースサイト）
//   - report（iReport: 製品名）
//   - okawari, clr（別名。正式名の案内で足りる）
//   - change（オプションなしでは実行できず、案内どおりに打ってもエラーになる）
//
// kick・check・block はモデレーター専用のため案内しない。
var missingPrefixTypoCommands = map[string]struct{}{
	"in":     {},
	"out":    {},
	"info":   {},
	"seat":   {},
	"break":  {},
	"resume": {},
	"rank":   {},
	"clear":  {},
}

// missingPrefixNumberCommands は、`<コマンド名> <数字>` の形で案内する一般利用者向けのコマンド名と、
// 正しい書き方で数字の前に付けるオプション名。break は `!break 30` と書けず、`!break min=30` と書く。
var missingPrefixNumberCommands = map[string]string{
	"more":  "",
	"break": TimeOptionPrefix,
	"order": "",
}

// DetectMissingPrefixHint は、`!` や `/` を付け忘れたコマンドらしい発言かどうかを判定する純粋関数。
// message は FormatStringToParse で整形した発言を渡す。発言全体が次のどれかに一致したときだけ案内の対象にする。
//
//   - `i` + 一般利用者向けのコマンド名だけ（例: `iseat`）
//   - `in <席番号>`（例: `in 117`）
//   - `more <数字>` / `break <数字>` / `order <数字>`
//
// 英字の大文字・小文字は ASCII の範囲だけ区別しない。数字は半角・全角の両方を認め、1〜3桁に限る。
// `!` / `/` で始まる発言や、上のどれにも一致しない発言は MissingPrefixHintNone を返す。
func DetectMissingPrefixHint(message string) MissingPrefixHint {
	fields := strings.Fields(message)
	switch len(fields) {
	case 1:
		name, ok := strings.CutPrefix(toLowerASCII(fields[0]), "i")
		if !ok {
			return MissingPrefixHint{}
		}
		if _, ok := missingPrefixTypoCommands[name]; !ok {
			return MissingPrefixHint{}
		}
		return MissingPrefixHint{Kind: MissingPrefixHintAddPrefix, Example: CommandPrefix + name}
	case 2:
		name := toLowerASCII(fields[0])
		num, ok := parseMissingPrefixHintNumber(fields[1])
		if !ok {
			return MissingPrefixHint{}
		}
		if name == "in" {
			return MissingPrefixHint{Kind: MissingPrefixHintSeatOrAnySeat, SeatID: num}
		}
		if optionPrefix, ok := missingPrefixNumberCommands[name]; ok {
			return MissingPrefixHint{
				Kind:    MissingPrefixHintAddPrefix,
				Example: CommandPrefix + name + HalfWidthSpace + optionPrefix + strconv.Itoa(num),
			}
		}
	}
	return MissingPrefixHint{}
}

// parseMissingPrefixHintNumber は半角・全角の数字だけからなる1〜3桁の正の整数を読む。
// 0 は席番号としても延長・休憩の分としても意味を持たないため対象にしない。
func parseMissingPrefixHintNumber(s string) (int, bool) {
	runes := []rune(s)
	if len(runes) == 0 || len(runes) > missingPrefixHintMaxDigits {
		return 0, false
	}
	num := 0
	for _, r := range runes {
		switch {
		case '0' <= r && r <= '9':
			num = num*10 + int(r-'0')
		case '０' <= r && r <= '９':
			num = num*10 + int(r-'０')
		default:
			return 0, false
		}
	}
	if num == 0 {
		return 0, false
	}
	return num, true
}
