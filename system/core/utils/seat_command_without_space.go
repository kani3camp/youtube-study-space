package utils

import "regexp"

var (
	// seatCommandWithoutSpaceRegex は、`!54数学` のように席番号（1〜3桁）の直後から作業名やオプションが始まる発言。
	// 日本語の文字の後には文字か数字が続き、英字は3文字以上続くものだけを読む。
	// `!54番`・`!100点`・`!3D`・`!5w` のように、1文字か2文字だけの語は作業名とみなさない。
	seatCommandWithoutSpaceRegex = regexp.MustCompile(
		`(?s)^([!/] *[0-9]{1,3})([\p{Han}\p{Hiragana}\p{Katakana}][\p{L}\p{N}].*|[a-zA-Z]{3}.*)$`)

	// numberUnitRegex は、数字と合わせて時間・順番・回数などを表す語。作業名には読まない。
	// 作業名の先頭にもよく来る字（人・回・年・日）は、`3人で`・`3回目`・`1日1問` のような続き方のときだけ外す。
	// 語をすべて並べることは目指さない。足すのは、入室ではない発言が実際に誤って読まれたときに限る。
	numberUnitRegex = regexp.MustCompile(
		`^(?:[分時时秒週月点位番席号級限]` +
			`|[個个]?半?小[時时]|[かカヵヶケ個个]月|じかん|[ふぷ]ん|ページ` +
			`|[人回年日](?:[^\p{Han}\p{Katakana}]|[目間前後生])` +
			`|(?i:min|minute|hour|sec|second|day|week|month|year)[sS]?(?:[^a-zA-Z]|$)` +
			// `!0rder`・`!0kawari`・`!1nfo` は、`o` と `i` を数字に打ち間違えたコマンド。
			`|(?i:rder|kawari|nfo)(?:[^a-zA-Z]|$))`)
)

// CutSeatCommandWithoutSpace は、`!54数学` のように席番号と作業名の間の空白を忘れた入室らしい発言を、
// 席番号まで（`!54`）と残り（`数学`）に分ける純粋関数。そう読めない発言では ok=false を返す。
// message は、先頭の `!` / `/` を半角にそろえた発言を渡す。席が存在するかは判定しない。
//
// 入室のつもりではない発言で席に着かせないよう、迷う形は ok=false にする。
// ok=false の発言は、空白を入れれば（`!54 分析`）どの作業名でも入室できる。
func CutSeatCommandWithoutSpace(message string) (seatCommand, args string, ok bool) {
	m := seatCommandWithoutSpaceRegex.FindStringSubmatch(message)
	if m == nil || numberUnitRegex.MatchString(m[2]) {
		return "", "", false
	}
	return m[1], m[2], true
}
