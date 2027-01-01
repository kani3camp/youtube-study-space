package utils

import "regexp"

// commandPrefixPattern は、発言の先頭の `!` / `/` と、その後の空白。空白の範囲は strings.Fields と同じ。
const commandPrefixPattern = `^[!/][\s\v\x{85}\p{Z}]*`

// koreanWorkNamePattern は、席番号に直接つながっていても作業名だと分かる、勉強・仕事・趣味の韓国語の語。
// 韓国語は数える語がとても多く（`2달동안`・`2박3일`・`2잔`）、外す語を並べても、着席中の人の席を移す誤りを防げないため、読む語だけを並べる。
// 数える語と続きの語に分けても読める語は足さない（`2개발표` は「発表2つ」、`2번역할` は「2番の役」、`2과학습` は「2課の学習」）。
// 続く字によって別の意味になる語は、そう読める字が続くときに外す（`2공부터` は「2から」）。
// 課題・宿題・試験・仕事・楽器のように、それ自体を数えられる語も足さない（`2과제중 1개만 끝냈어요` は「課題2つのうち1つだけ終えた」、`2피아노` は「2台ピアノ」）。
const koreanWorkNamePattern = `(?:공부(?:[^터끝종그]|$)|독서(?:[^실]|$)` +
	`|수학|영어|한국어|일본어|중국어|독일어|프랑스어|스페인어|토익|토플|암기|글쓰기|코딩|프로그래밍|뜨개질)`

var (
	// seatCommandWithoutSpaceRegex は、`!54数学` のように席番号（1〜3桁）の直後から始まる作業名やオプションの先頭。
	// 日本語の文字の後には文字か数字が続き、英字は3文字以上続くものだけを読む。
	// `!54番`・`!100点`・`!3D`・`!5w` のように、1文字か2文字だけの語は作業名とみなさない。
	// 韓国語は、koreanWorkNamePattern の語で始まるものだけを読む。
	seatCommandWithoutSpaceRegex = regexp.MustCompile(
		`(` + commandPrefixPattern + `[0-9]{1,3})(?:[\p{Han}\p{Hiragana}\p{Katakana}][\p{L}\p{N}]|[a-zA-Z]{3}|` + koreanWorkNamePattern + `)`)

	// notWorkNameRegex は、番号に直接つながっていると、時間・順番・金額・別の操作などと読める語。作業名には読まない。
	// 作業名の先頭にもよく来る字（人・回・年・日）は、`3人で`・`3回目`・`5日半` のような続き方のときだけ外す。
	// 語をすべて並べることは目指さない。足すのは、入室ではない発言が実際に誤って読まれたときに限る。
	notWorkNameRegex = regexp.MustCompile(
		`^(?:分(?:[^析]|$)|[時时秒週月点位番席号級限百千万億円]` +
			`|[個个]?半?小[時时]|[かカヵヶケ個个]月|じかん|[ふぷ]ん|ページ` +
			`|[人回年日](?:[^\p{Han}\p{Katakana}]|[目間前後生半])` +
			`|(?:(?:作業)?再開|休憩|退室|退席|延長|終了)+(?:開始|終わり)?(?:[^\p{Han}\p{Katakana}]|中|$)` +
			`|(?i:(?:min|minute|hour|hr|sec|second|day|week|month|year)s?` +
			// コマンド名。`!work` は入室なので含めない。`o` と `i` は、数字に打ち間違えた形（`!0rder`・`!1nfo`）も外す。
			`|out|i?nfo|change|seat|report|more|o?kawari|rank|break|rest|chill|resume|o?rder|clear|clr` +
			`|kick|check|block|app|mypage|page)(?:[^a-zA-Z]|$))`)
)

// CutSeatCommandWithoutSpace は、`!54数学` のように席番号と作業名の間の空白を忘れた入室らしい発言を、
// 席番号まで（`!54`）と残り（`数学`）に分ける純粋関数。そう読めない発言では ok=false を返す。
// message は、先頭の `!` / `/` を半角にそろえた発言を渡す。席が存在するかは判定しない。
//
// 着席中の人が書くと席を移るため、入室のつもりか迷う形は ok=false にする。
// ok=false の発言は、空白を入れれば（`!54 点検`）どの作業名でも入室できる。
func CutSeatCommandWithoutSpace(message string) (seatCommand, args string, ok bool) {
	m := seatCommandWithoutSpaceRegex.FindStringSubmatch(message)
	if m == nil {
		return "", "", false
	}
	seatCommand, args = m[1], message[len(m[1]):]
	if notWorkNameRegex.MatchString(args) {
		return "", "", false
	}
	return seatCommand, args, true
}
