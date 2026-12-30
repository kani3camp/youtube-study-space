package utils

import (
	"strconv"
	"strings"
)

// seatNumberHintMaxDigits は、席番号の案内の対象にする作業名の最大桁数。
// `!in 2026` のような年や数量らしい数字を対象から外す（付け忘れの案内 DetectMissingPrefixHint と同じ上限）。
const seatNumberHintMaxDigits = 3

// SeatNumberHint は DetectSeatNumberHint の判定結果。
type SeatNumberHint struct {
	// SeatID は、作業名として書かれた席番号。
	SeatID int
	// IsMemberSeat は、`/in` で書かれたか（メンバー席の案内か）。
	IsMemberSeat bool
}

// DetectSeatNumberHint は、`!in 117` のように席番号のつもりで書かれた作業名かどうかを判定する純粋関数。
// パーサー（ParseCommandWithOptions）の結果は変えず、入室の処理が終わったあとの案内にだけ使う。
// commandString は発言そのままで、`!` / `/` の全角と空白は FormatStringToParse と同じ規則で整える。
//
// 次をすべて満たすときだけ ok=true を返す。
//   - コマンドが `!in` または `/in`（`!work`・`!席番号` などは対象外）
//   - 作業名の全体が半角数字の1〜3桁で、0 ではない（`117`。`117 過去問` や `2026` は対象外）
//   - `work` オプションで作業名を明示していない（`!in work 117` は作業名として書いたとみなす）
//
// `min` と `order` の指定があってもよい（`!in 117 min 60`）。ただし、値のない `min` だけが付くとき（`!in 30 min=`）は、
// 数字が席番号ではなく時間（30分）のつもりと考えられるため対象外にする。席が使用中か、席が存在するか、
// 本人がどの席にいるかは判定しない。
func DetectSeatNumberHint(commandString string) (hint SeatNumberHint, ok bool) {
	fields := strings.Fields(FormatStringToParse(commandString))
	if len(fields) < 2 {
		return SeatNumberHint{}, false
	}

	var isMemberSeat bool
	switch toLowerASCII(fields[0]) {
	case InCommand:
		isMemberSeat = false
	case MemberInCommand:
		isMemberSeat = true
	default:
		return SeatNumberHint{}, false
	}

	argStr := strings.Join(fields[1:], HalfWidthSpace)
	options, message := ParseMinWorkOrderOptions(argStr)
	if message != "" || options == nil || !options.IsWorkNameSet {
		return SeatNumberHint{}, false
	}
	for _, field := range fields[1:] {
		if isWorkNameOptionKey(field) {
			return SeatNumberHint{}, false
		}
		isMin := field == TimeOptionKey || field == workNameWordMark+TimeOptionKey || field == workNameWordMark+"m"
		if isMin && !options.IsDurationMinSet {
			return SeatNumberHint{}, false
		}
	}

	seatID, ok := parseHalfWidthSeatNumber(options.WorkName)
	if !ok {
		return SeatNumberHint{}, false
	}
	return SeatNumberHint{SeatID: seatID, IsMemberSeat: isMemberSeat}, true
}

// parseHalfWidthSeatNumber は半角数字だけからなる1〜3桁の正の整数を読む。
func parseHalfWidthSeatNumber(s string) (int, bool) {
	if len(s) == 0 || len(s) > seatNumberHintMaxDigits {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || '9' < r {
			return 0, false
		}
	}
	num, err := strconv.Atoi(s)
	if err != nil || num == 0 {
		return 0, false
	}
	return num, true
}
