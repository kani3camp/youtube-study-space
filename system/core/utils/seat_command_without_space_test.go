package utils

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/i18n"
)

func TestParseCommand_SeatNumberWithoutSpaceIsReadLikeWithSpace(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())

	tests := []struct {
		input     string
		withSpace string
		isMember  bool
		seatID    int
		workName  string
	}{
		{input: "!54数学", withSpace: "!54 数学", seatID: 54, workName: "数学"},
		{input: "！54数学", withSpace: "！54 数学", seatID: 54, workName: "数学"},
		{input: "! 54数学", withSpace: "! 54 数学", seatID: 54, workName: "数学"},
		{input: "/3数学", withSpace: "/3 数学", isMember: true, seatID: 3, workName: "数学"},
		{input: "／3数学", withSpace: "／3 数学", seatID: 3, workName: "数学"},
		{input: "!0数学", withSpace: "!0 数学", seatID: 0, workName: "数学"},
		{input: "!117数学", withSpace: "!117 数学", seatID: 117, workName: "数学"},
		{input: "!54数学 過去問", withSpace: "!54 数学 過去問", seatID: 54, workName: "数学 過去問"},
		{input: "!54数学 m=60", withSpace: "!54 数学 m=60", seatID: 54, workName: "数学"},
		{input: "!54数学　min=60　order=3", withSpace: "!54 数学 min=60 order=3", seatID: 54, workName: "数学"},
		{input: "!54数学 m", withSpace: "!54 数学 m", seatID: 54, workName: "数学 m"},
		{input: "!54数学m", withSpace: "!54 数学m", seatID: 54, workName: "数学m"},
		{input: "!54work=数学 m=60", withSpace: "!54 work=数学 m=60", seatID: 54, workName: "数学"},
		{input: "!54数学" + TestEmoji360Min0, withSpace: "!54 数学" + TestEmoji360Min0, isMember: true, seatID: 54, workName: "数学"},
		{input: "!54データ分析", withSpace: "!54 データ分析", seatID: 54, workName: "データ分析"},
		{input: "!54もくもく", withSpace: "!54 もくもく", seatID: 54, workName: "もくもく"},
		{input: "!54日本語", withSpace: "!54 日本語", seatID: 54, workName: "日本語"},
		{input: "!54人工知能", withSpace: "!54 人工知能", seatID: 54, workName: "人工知能"},
		{input: "!54個人開発", withSpace: "!54 個人開発", seatID: 54, workName: "個人開発"},
		{input: "!54問題集", withSpace: "!54 問題集", seatID: 54, workName: "問題集"},
		{input: "!54中3数学", withSpace: "!54 中3数学", seatID: 54, workName: "中3数学"},
		{input: "!54Math", withSpace: "!54 Math", seatID: 54, workName: "Math"},
		{input: "!54AWS SAA", withSpace: "!54 AWS SAA", seatID: 54, workName: "AWS SAA"},
		{input: "!54分析", withSpace: "!54 分析", seatID: 54, workName: "分析"},
		{input: "!54分析の課題 m=60", withSpace: "!54 分析の課題 m=60", seatID: 54, workName: "分析の課題"},
		// 除外する語と同じ字で始まる、ふつうの作業名
		{input: "!54延長コード作り", withSpace: "!54 延長コード作り", seatID: 54, workName: "延長コード作り"},
		{input: "!54再開発の資料", withSpace: "!54 再開発の資料", seatID: 54, workName: "再開発の資料"},
		{input: "!54restaurant", withSpace: "!54 restaurant", seatID: 54, workName: "restaurant"},
		{input: "!54outline", withSpace: "!54 outline", seatID: 54, workName: "outline"},
		{input: "!54application", withSpace: "!54 application", seatID: 54, workName: "application"},
		{input: "!54数学\n英語", withSpace: "!54 数学\n英語", seatID: 54, workName: "数学 英語"},
		{input: "!54minecraft", withSpace: "!54 minecraft", seatID: 54, workName: "minecraft"},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, message := ParseCommand(tt.input, tt.isMember)
			require.Empty(t, message)
			require.Equal(t, In, got.CommandType)
			assert.True(t, got.InOption.IsSeatIDSet)
			assert.Equal(t, tt.seatID, got.InOption.SeatID)
			assert.Equal(t, tt.workName, got.InOption.MinWorkOrderOption.WorkName)

			want, wantMessage := ParseCommand(tt.withSpace, tt.isMember)
			assert.Empty(t, wantMessage)
			assert.Equal(t, want, got)
		})
	}

	t.Run("オプションの誤りの案内も同じ", func(t *testing.T) {
		_, message := ParseCommand("!54数学 m=abc", false)
		_, want := ParseCommand("!54 数学 m=abc", false)
		assert.NotEmpty(t, message)
		assert.Equal(t, want, message)
	})
}

func TestParseCommand_NumbersThatAreNotSeatEntriesStayInvalid(t *testing.T) {
	inputs := []string{
		// 時間・日付
		"!30分", "!30分 数学", "!30分休憩", "!1時間", "!1時間半", "!10時から", "!30秒", "!3週間", "!12月25日",
		"!3か月", "!3ヶ月", "!30分鐘", "!1小时", "!2個小時", "!1個半小時", "!1じかん", "!30ぷん",
		"!54min", "!30mins", "!54min=60", "!1hour30min", "!2Hours", "!1h30m", "!30m", "!30MIN", "!30ｍｉｎ", "!3days", "!10:30",
		"!5日半", "!5年半", "!5hr", "!5hrs", "!5HRS 数学",
		// 金額・大きい数
		"!500円", "!500円ください", "!5百円", "!5千円", "!5万5000円", "!5万人", "!5億円",
		// 別の操作
		"!5再開", "!5再開します", "!5作業再開", "!5退席", "!5休憩開始", "!5休憩終わり", "!5休憩", "!5休憩します", "!5休憩 10", "!5休憩終了", "!5休憩中", "!5延長中", "!5退室", "!5延長", "!5終了です",
		"!5break", "!5break 10", "!5Rest", "!5out", "!5more 30", "!5order 2", "!5order=2", "!5seat", "!5check 3",
		// 数量・順番
		"!100点", "!100点とった", "!2人", "!3人で勉強", "!1位", "!3回目", "!3回", "!3日目", "!1日1問", "!3年生", "!2級",
		"!10ページ", "!3つ", "!50%", "!3.5", "!1-2", "!1/2", "!2024年", "!2024年度の目標", "!1000数学",
		// 席番号だけを言っているもの
		"!54番", "!54番席", "!54番 数学", "!54席", "!54号室",
		// 記号・1〜2文字の英字・ほかの文字
		"!54!", "!54！", "!54😀", "!54、数学", "!54_数学", "!3D", "!3Dモデリング", "!5w 数学", "!4K動画", "!1st",
		// コマンドの打ち間違い
		"!0ut", "!0rder 5", "!0kawari", "!1n", "!1nfo",
		// 負の数・空白の後の別の文字
		"!-5数学",
	}
	for _, input := range inputs {
		t.Run(input, func(t *testing.T) {
			got, message := ParseCommand(input, false)
			assert.Empty(t, message)
			assert.Equal(t, &CommandDetails{CommandType: InvalidCommand}, got)
		})
	}
}

// 除外する語も、空白を入れれば今までどおり作業名になる。
func TestParseCommand_OperationWordsAfterSpaceStayWorkNames(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())

	for _, word := range []string{"再開", "作業再開", "退席", "休憩開始", "休憩終わり"} {
		t.Run(word, func(t *testing.T) {
			got, message := ParseCommand("!5 "+word, false)
			require.Empty(t, message)
			require.Equal(t, In, got.CommandType)
			assert.Equal(t, 5, got.InOption.SeatID)
			assert.Equal(t, word, got.InOption.MinWorkOrderOption.WorkName)
		})
	}
}

func TestParseCommand_KoreanWorkNameWithoutSpaceIsReadLikeWithSpace(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())

	for _, args := range []string{
		"독서", "독서 min=60", "공부", "공부중ㅋㅋ", "공부할게요", "수학", "수학공부", "영어 공부", "한국어", "일본어", "코딩 m=30 o=1", "토익 공부",
		"프로그래밍", "뜨개질",
		// 時間は、作業名より後ろなら作業名の一部
		"공부 1시간", "독서 30분",
	} {
		t.Run(args, func(t *testing.T) {
			got, message := ParseCommand("!12"+args, false)
			require.Empty(t, message)
			require.Equal(t, In, got.CommandType)
			assert.Equal(t, 12, got.InOption.SeatID)

			want, _ := ParseCommand("!12 "+args, false)
			assert.Equal(t, want, got)
		})
	}

	got, _ := ParseCommand("／１２독서", true)
	require.Equal(t, In, got.CommandType)
	assert.True(t, got.InOption.IsMemberSeat)
	assert.Equal(t, "독서", got.InOption.MinWorkOrderOption.WorkName)
}

func TestParseCommand_KoreanNumbersThatAreNotSeatEntriesStayInvalid(t *testing.T) {
	for _, input := range []string{
		// 時間・日付
		"!30분", "!30분만", "!30분 공부", "!30분동안", "!2시간", "!2시간만 공부", "!2시간반", "!3시까지", "!3시반", "!30초만", "!12월25일", "!3개월", "!3개월동안",
		"!3일", "!3일정도", "!3일동안", "!2주", "!2주일", "!2주간", "!5년동안", "!3교시", "!3학년",
		// 数量・順番
		"!5명", "!5명이서", "!3회", "!3회차", "!3회의", "!1번", "!1번째", "!5개", "!5개인데", "!1등급", "!1위", "!100점", "!10문제", "!3단계", "!10페이지", "!3인분", "!500원", "!50프로", "!5만원", "!3사람",
		// 席番号だけを言っているもの
		"!12번", "!12번 수학", "!12번으로", "!12번자리", "!12자리", "!12좌석", "!12까지", "!12으로 갈게요", "!12입니다",
		// 別の操作
		"!12퇴장", "!12퇴장할게요", "!12퇴실", "!12휴식", "!12휴식 10", "!12쉬는시간", "!12연장", "!30연장", "!12종료", "!12끝났어요", "!12재개", "!12시작", "!12다시", "!12나갈게요", "!12이동", "!12입장", "!12주문", "!3강퇴",
		// 数える語（並べきれないほど多い）
		"!2달동안", "!2달 공부", "!2박3일", "!2여명", "!2잔주세요", "!2마리", "!2바퀴", "!2판", "!2줄", "!2곳", "!2살", "!2편 보기", "!2통", "!2쪽", "!2그루", "!2켤레", "!3차시험", "!2배속",
		// 作業名と同じ字で始まるが、数える語の続きとも読めるもの
		"!2개발표", "!2번역할", "!2과학습", "!2과제출", "!2과제목", "!2공부터", "!2인강의", "!2회계속", "!2일기준", "!2화학습", "!2통계속",
		"!2공부끝", "!2공부종료", "!2독서실",
		"!2과제", "!2과제중 1개만 끝냈어요", "!2과제를 다 했어요", "!2숙제 끝냈어요", "!2시험 남았어요", "!2업무 끝", "!2피아노 4핸즈 곡 연습",
		"!2에있어요", "!2나왔어요", "!2멈춰",
		// 作業名にもなるが、迷うので読まない語。空白を入れれば入室できる
		"!12분석", "!12개발", "!12번역", "!12과학", "!12회계", "!12인강", "!12백준", "!12프로젝트", "!12중3수학",
		// 1文字だけの語・字母だけ
		"!12책 읽기", "!12ㅋㅋ", "!12ㅋㅋㅋ", "!12넵ㅋㅋ", "!12ㅠㅠ",
		"!1000독서", "!-5독서",
	} {
		t.Run(input, func(t *testing.T) {
			got, message := ParseCommand(input, false)
			assert.Empty(t, message)
			assert.Equal(t, &CommandDetails{CommandType: InvalidCommand}, got)
		})
	}
}

func TestCutSeatCommandWithoutSpace(t *testing.T) {
	seatCommand, args, ok := CutSeatCommandWithoutSpace("/12数学 min=60")
	require.True(t, ok)
	assert.Equal(t, "/12", seatCommand)
	assert.Equal(t, "数学 min=60", args)

	for _, message := range []string{"", "!", "54数学", "!54", "!54 数学", "!in数学", "!in 54数学"} {
		_, _, ok := CutSeatCommandWithoutSpace(message)
		assert.False(t, ok, message)
	}
}

func TestParseCommand_FullWidthSeatNumberIsReadLikeHalfWidth(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())

	for input, halfWidth := range map[string]string{
		"!５４":           "!54",
		"！５４":           "!54",
		"! ５４":          "! 54",
		"!5４ 数学":        "!54 数学",
		"!５４　数学　m＝60":   "!54 数学 m=60",
		"!５４数学":         "!54数学",
		"／３":            "/3",
		"!０":            "!0",
		"!５４ ２０２４年の過去問": "!54 ２０２４年の過去問",
	} {
		t.Run(input, func(t *testing.T) {
			got, message := ParseCommand(input, false)
			want, wantMessage := ParseCommand(halfWidth, false)
			require.Equal(t, In, want.CommandType)
			assert.Equal(t, want, got)
			assert.Equal(t, wantMessage, message)
		})
	}

	t.Run("時間や年は席番号に読まない", func(t *testing.T) {
		for _, input := range []string{"！３０分", "!２０２４年", "!５０％", "!３Ｄ"} {
			got, message := ParseCommand(input, false)
			assert.Empty(t, message)
			assert.Equal(t, &CommandDetails{CommandType: InvalidCommand}, got, input)
		}
	})

	t.Run("コマンドの引数の全角の数字は変えない", func(t *testing.T) {
		got, message := ParseCommand("!in ５４", false)
		assert.Empty(t, message)
		assert.False(t, got.InOption.IsSeatIDSet)
		assert.Equal(t, "５４", got.InOption.MinWorkOrderOption.WorkName)

		got, message = ParseCommand("!５４ min=６０", false)
		assert.Nil(t, got)
		assert.NotEmpty(t, message)
	})
}

// メンバーの発言は2回整形されるため、メンバーでない人だけ結果が変わらないことも確かめる。
func TestParseCommand_WhitespaceAfterPrefixIsIgnoredBeforeSeatNumber(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())

	want, _ := ParseCommand("!54 数学 m=60", false)
	for _, space := range []string{" ", "  ", "　", "\t", "\n", "\r\n", "\v", "\u0085", "\u00a0", "\u2003"} {
		for _, rest := range []string{"54数学 m=60", "５４数学 m=60", "５４ 数学 m=60"} {
			for _, isMember := range []bool{false, true} {
				got, message := ParseCommand("!"+space+rest, isMember)
				assert.Empty(t, message)
				assert.Equal(t, want, got, "%q member=%v", space+rest, isMember)
			}
		}
	}
}

func TestCutSeatCommandWithoutSpace_CommandNamesAreNotWorkNames(t *testing.T) {
	for _, command := range []string{
		InCommand, OutCommand, InfoCommand, MyCommand, ChangeCommand, SeatCommand, ReportCommand, MoreCommand, OkawariCommand,
		RankCommand, BreakCommand, RestCommand, ChillCommand, ResumeCommand, OrderCommand, ClearCommand, ClearShortCommand,
		KickCommand, CheckCommand, BlockCommand, MyPageCommand, MyPageAliasMyPageCommand, MyPageAliasPageCommand,
	} {
		_, _, ok := CutSeatCommandWithoutSpace("!5" + command[len(CommandPrefix):])
		assert.False(t, ok, command)
	}
}
