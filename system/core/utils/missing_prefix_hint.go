package utils

import (
	"slices"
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
	// Example は MissingPrefixHintAddPrefix のときのそのまま実行できる書き方（例: `!seat`、`!more 30`、`!in work …`）。
	Example string
	// SeatID は MissingPrefixHintSeatOrAnySeat のときの席番号。
	SeatID int
}

// missingPrefixHintMaxDigits は案内の対象にする数字の最大桁数。
// `in 2026` のような年や数量らしい数字を対象から外す。
const missingPrefixHintMaxDigits = 3

// missingPrefixTypoExamples は、`!` を `i` と打ち間違えた形（`i` + コマンド名）で案内する一般利用者向けのコマンド名と、
// その案内で見せる書き方。それだけでは実行できないコマンドには、引数の例を付ける。
//
// `imy`（"I miss you" の略）や `iwork`（製品名）のように別の意味で発言されうるものもあるが、
// 自習室のチャットではコマンドの打ち間違いのほうが多いとみて、誤って反応することを許容して含める。
// kick・check・block はモデレーター専用のため案内しない。
var missingPrefixTypoExamples = map[string]string{
	"in":      "!in",
	"out":     "!out",
	"info":    "!info",
	"my":      "!my min 60",
	"change":  "!change work …",
	"work":    "!work …",
	"seat":    "!seat",
	"report":  "!report …",
	"more":    "!more",
	"okawari": "!okawari",
	"rank":    "!rank",
	"break":   "!break",
	"rest":    "!rest",
	"chill":   "!chill",
	"resume":  "!resume",
	"order":   "!order 1",
	"clear":   "!clear",
	"clr":     "!clr",
}

// missingPrefixNumberCommands は、`<コマンド名> <数字>` の形で案内する一般利用者向けのコマンド名。
// 数字だけを引数に取れるコマンドに限る。
var missingPrefixNumberCommands = map[string]struct{}{
	"more":  {},
	"break": {},
	"order": {},
}

// missingPrefixBareCommands は、コマンド名だけの発言で案内する、一般利用者向けのコマンド名。
//
// 次のものは、単独で普通の返事や感想として発言されうるため含めない。
//   - more, clear, rest, chill, work, my, order
//   - change, report（それだけでは実行できない）
var missingPrefixBareCommands = map[string]struct{}{
	"in":     {},
	"out":    {},
	"info":   {},
	"seat":   {},
	"break":  {},
	"resume": {},
	"rank":   {},
}

// missingPrefixOptionCommands は、`<コマンド名> <オプション名> <値>` の形で案内するコマンド名と、使えるオプション名。
// order オプションは、`in order to …` のような普通の文と区別できないため含めない。
var missingPrefixOptionCommands = map[string][]string{
	"in":     {WorkNameOptionKey, TimeOptionKey},
	"change": {WorkNameOptionKey, TimeOptionKey},
	"more":   {TimeOptionKey},
	"break":  {TimeOptionKey},
}

// missingPrefixWorkNameSample は、案内の例で作業名の代わりに見せる文字。
// 発言中の作業名には URL などが入りうるため、Bot の返信でそのまま繰り返さない。
const missingPrefixWorkNameSample = "…"

// DetectMissingPrefixHint は、`!` や `/` を付け忘れたコマンドらしい発言かどうかを判定する純粋関数。
// message は FormatStringToParse で整形した発言を渡す。次のどれかの形だけを案内の対象にする。
// 最後の形だけは、オプションのあとに続く語を見ない。それ以外は、発言全体が一致したときに限る。
//
//   - `i` + 一般利用者向けのコマンド名だけ（例: `iseat`）
//   - `in <席番号>`（例: `in 117`）
//   - `more <数字>` / `break <数字>` / `order <数字>`
//   - コマンド名だけ（例: `in`、`out`）
//   - コマンド名のあとにオプションが続くもの（例: `in work=数学 min=60`、`break min 10`）
//
// 数字とオプションの形では、コマンド名の前に `i` が付いていてもよい（例: `iin 117`、`imore 30`）。
// 英字の大文字・小文字は ASCII の範囲だけ区別しない。数字は半角・全角の両方を認め、1〜3桁に限る。
// `!` / `/` で始まる発言や、上のどれにも一致しない発言は MissingPrefixHintNone を返す。
func DetectMissingPrefixHint(message string) MissingPrefixHint {
	fields := strings.Fields(message)
	if hint := detectMissingPrefixOption(fields); hint.Kind != MissingPrefixHintNone {
		return hint
	}
	switch len(fields) {
	case 1:
		word := toLowerASCII(fields[0])
		if _, ok := missingPrefixBareCommands[word]; ok {
			return MissingPrefixHint{Kind: MissingPrefixHintAddPrefix, Example: CommandPrefix + word}
		}
		if name, ok := strings.CutPrefix(word, "i"); ok {
			if example, ok := missingPrefixTypoExamples[name]; ok {
				return MissingPrefixHint{Kind: MissingPrefixHintAddPrefix, Example: example}
			}
		}
	case 2:
		name := trimTypoPrefix(toLowerASCII(fields[0]))
		num, ok := parseMissingPrefixHintNumber(fields[1])
		if !ok {
			return MissingPrefixHint{}
		}
		if name == "in" {
			return MissingPrefixHint{Kind: MissingPrefixHintSeatOrAnySeat, SeatID: num}
		}
		if _, ok := missingPrefixNumberCommands[name]; ok {
			return MissingPrefixHint{
				Kind:    MissingPrefixHintAddPrefix,
				Example: CommandPrefix + name + HalfWidthSpace + strconv.Itoa(num),
			}
		}
	}
	return MissingPrefixHint{}
}

// trimTypoPrefix は、`i` + 案内対象のコマンド名なら、`i` を除いたコマンド名を返す。それ以外はそのまま返す。
func trimTypoPrefix(word string) string {
	if name, ok := strings.CutPrefix(word, "i"); ok {
		if _, ok := missingPrefixTypoExamples[name]; ok {
			return name
		}
	}
	return word
}

// detectMissingPrefixOption は、`<コマンド名> <オプション名> <値>` または `<コマンド名> <オプション名>=<値>` で
// 始まる発言に、最初のオプションまでの書き方を案内する。
func detectMissingPrefixOption(fields []string) MissingPrefixHint {
	if len(fields) < 2 {
		return MissingPrefixHint{}
	}
	name := trimTypoPrefix(toLowerASCII(fields[0]))
	option, value, found := strings.Cut(fields[1], "=")
	if !found && len(fields) >= 3 {
		value = fields[2]
	}
	if value == "" || !slices.Contains(missingPrefixOptionCommands[name], option) {
		return MissingPrefixHint{}
	}

	sample := missingPrefixWorkNameSample
	if option == TimeOptionKey {
		num, ok := parseMissingPrefixHintNumber(value)
		if !ok {
			return MissingPrefixHint{}
		}
		sample = strconv.Itoa(num)
	}
	return MissingPrefixHint{
		Kind:    MissingPrefixHintAddPrefix,
		Example: strings.Join([]string{CommandPrefix + name, option, sample}, HalfWidthSpace),
	}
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
