package utils

import "regexp"

// commandPrefixPattern は、発言の先頭の `!` / `/` と、その後の空白。空白の範囲は strings.Fields と同じ。
const commandPrefixPattern = `^[!/][\s\v\x{85}\p{Z}]*`

var (
	// seatCommandWithoutSpaceRegex は、`!54数学` のように席番号（1〜3桁）の直後から始まる作業名やオプションの先頭。
	// 日本語の文字の後には文字か数字が続き、英字は3文字以上続くものだけを読む。
	// `!54番`・`!100点`・`!3D`・`!5w` のように、1文字か2文字だけの語は作業名とみなさない。
	// ハングルは音節だけを見る。`!5ㅋㅋ` のような字母だけの笑い声は作業名とみなさない。
	seatCommandWithoutSpaceRegex = regexp.MustCompile(
		`(` + commandPrefixPattern + `[0-9]{1,3})(?:[\p{Han}\p{Hiragana}\p{Katakana}][\p{L}\p{N}]|[가-힣][가-힣a-zA-Z0-9]|[a-zA-Z]{3})`)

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

	// notKoreanWorkNameRegex は、notWorkNameRegex の韓国語版。番号につながっていると、時間・数・順番・席・別の操作などと読める語。
	// 韓国語は助詞や次の語が空白なしで続く（`30분만`・`3번으로`）ため、後ろの字を問わずに外す。
	notKoreanWorkNameRegex = regexp.MustCompile(
		`^(?:[분시초일월년주번명원회개위등점급인강과세살층호반차배석만천백억장권쪽]` +
			`|페이지|문제|단계|단원|교시|학년|학기|사람|퍼센트|프로|키로|킬로|미터` +
			`|자리|좌석|입장|입실|착석|이동|까지|부터|에서|으로|입니다|이요|이에요|예요` +
			`|퇴[장실근석]|휴[식게]|쉬|쉴|쉼|나[가갈감갑]|종료|끝|연장|재개|재시작|다시|시작|중단|정지|그만|변경|주문|취소|신고|확인)`)

	// koreanWorkNameRegex は、notKoreanWorkNameRegex の語と同じ字で始まるが、番号につながっていても作業名としか読めない語。
	// `3일정도`（3日くらい）の 일정 や `12개인데` の 개인 のように、数の続きとも読める語は足さない。
	koreanWorkNameRegex = regexp.MustCompile(
		`^(?:분석|분류|시험|시나리오|시스템|초등|일본|일러스트|일기(?:[^준]|$)|주식|주제|번역|명상|원서|원고` +
			`|회계(?:[^속]|$)|회화|개발|개념|인강|인공지능|인문|인터넷|과학|과제|과외|세계사|세무|세미나|반도체|반복|차트|배경` +
			`|석사|만화|백준|백엔드|프로그래|프로그램|프로젝트)`)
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
	if notWorkNameRegex.MatchString(args) ||
		(notKoreanWorkNameRegex.MatchString(args) && !koreanWorkNameRegex.MatchString(args)) {
		return "", "", false
	}
	return seatCommand, args, true
}
