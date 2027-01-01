package utils

import (
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	i18nmsg "app.modules/core/i18n/typed"
)

var (
	emojiCommandRegex = regexp.MustCompile(EmojiCommandPrefix + `[^` + EmojiSide + `]*` + EmojiSide)
	emojiMinRegex     = regexp.MustCompile(MinString + `[0-9]*` + EmojiSide)

	// leadingNumberRegex は、発言の先頭の `!` / `/` と、それに続く数字。
	leadingNumberRegex = regexp.MustCompile(commandPrefixPattern + `[0-9０-９]+`)

	// hyphenOptionRegex は、`-` で値を区切った時間か注文のオプションの1語。値は、続く空白の後ろにあってもよい。
	// `o-level` や `m-1の練習` のような作業名をオプションと読まないよう、`-` の後ろが数字か on・off だけの語に限る。
	// 全角の数字と `分` は値として読めないが、作業名にせず、時間や番号の書き方の誤りとして案内するために含める。
	// on と off は、`!my min-off` の取り消しとして読む。
	hyphenOptionRegex = regexp.MustCompile(`^(min|m|order|o)-([+-]?[0-9０-９]+分?|on|off)?$`)

	// orderCommandEqualRegex は、`!order=3` のように番号を `=` でつないだ注文の先頭。
	orderCommandEqualRegex = regexp.MustCompile(`^! ?(?i:order)=`)

	// workNameCommandRegex は、作業名を `work` なしで書けるコマンドの先頭。
	workNameCommandRegex = regexp.MustCompile(`^[!/] ?(?i:in|work|w|change|[0-9]+) `)

	// numberOptionNameRegex は、時間か注文のオプション名だけの語。`w=order to pass` のように、作業名のオプションにつながっていてもよい。
	numberOptionNameRegex = regexp.MustCompile(`^((?:work|w)[=-])?(min|m|order|o)$`)

	// numberOptionValueRegex は、時間か注文の値として読む語の先頭。
	// `３`・`30分`・`=3`・`-` は値として読めないが、作業名にせず、書き方の誤りとして案内するために含める。
	numberOptionValueRegex = regexp.MustCompile(`^(?:=|[+-]?[0-9０-９]|-$)`)
)

// workNameWordMark は、オプション名と同じつづりの、作業名の語の先頭に付ける印。発言には現れない制御文字を使う。
const workNameWordMark = "\x00"

// ParseCommand コマンドを解析
func ParseCommand(fullString string, isMember bool) (*CommandDetails, string) {
	return ParseCommandWithOptions(fullString, isMember, ParseOptions{})
}

// ParseCommandWithOptions は ParseCommand に、環境によって有効にするコマンドの切り替えを加えたもの。
// opts がゼロ値のときの結果は ParseCommand と同じ。
func ParseCommandWithOptions(fullString string, isMember bool, opts ParseOptions) (*CommandDetails, string) {
	original := strings.TrimSpace(fullString)

	// メンバーの場合は絵文字コマンドを文字に置換
	if isMember {
		var message string
		fullString, message = ReplaceEmojiCommandToText(fullString)
		if message != "" {
			return nil, message
		}
		slog.Info("Replaced emoji command to text", "fullString", fullString)
	}

	// NOTE: 2回整形すると結果が変わるため（`w w x`）、絵文字の置換後に1回だけ行う。
	fullString = FormatStringToParse(fullString)
	slog.Info("formatted string", "fullString", strings.ReplaceAll(fullString, workNameWordMark, ""))

	if strings.HasPrefix(fullString, CommandPrefix) || strings.HasPrefix(fullString, MemberCommandPrefix) {
		slice := strings.Split(fullString, HalfWidthSpace)
		// コマンド名だけを ASCII 英字の大文字・小文字を区別せずに比較する。
		// 引数は入力どおりの先頭トークン境界で切り出し、作業名などの表記を保つ。
		commandToken := slice[0]
		argStr := strings.TrimPrefix(fullString, commandToken)
		commandName := toLowerASCII(commandToken)
		if opts.MyPageEnabled && isMyPageCommandName(commandName) {
			return &CommandDetails{CommandType: MyPage}, ""
		}
		switch commandName {
		case MemberInCommand:
			return ParseIn(argStr, true, false, 0)
		case InCommand:
			return ParseIn(argStr, false, false, 0)
		case MemberWorkCommand, MemberWorkShortCommand:
			return ParseIn(argStr, true, false, 0)
		case WorkCommand, WorkShortCommand:
			return ParseIn(argStr, false, false, 0)
		case OutCommand:
			return &CommandDetails{
				CommandType: Out,
			}, ""
		case InfoCommand:
			return ParseInfo(argStr)
		case MyCommand:
			if opts.MyPageEnabled && isMyPageMyOption(argStr) {
				return &CommandDetails{CommandType: MyPage}, ""
			}
			return ParseMy(argStr)
		case ChangeCommand:
			return ParseChange(argStr)
		case SeatCommand:
			return ParseSeat(argStr)
		case ReportCommand:
			// NOTE: !reportの場合は全文を送信する。
			// 本文をオプションとして書き換えないよう、整形前の発言から作る。
			body := strings.TrimSpace(strings.TrimLeft(original, CommandPrefix+CommandPrefixFullWidth))[len("report"):]
			return ParseReport(strings.Join(strings.Fields(commandToken+HalfWidthSpace+body), HalfWidthSpace))
		case KickCommand:
			return ParseKick(argStr, false)
		case MemberKickCommand:
			return ParseKick(argStr, true)
		case CheckCommand:
			return ParseCheck(argStr, false)
		case MemberCheckCommand:
			return ParseCheck(argStr, true)
		case BlockCommand:
			return ParseBlock(argStr, false)
		case MemberBlockCommand:
			return ParseBlock(argStr, true)
		case OkawariCommand:
			return ParseMore(argStr)
		case MoreCommand:
			return ParseMore(argStr)
		case RestCommand:
			return ParseBreak(argStr)
		case ChillCommand:
			return ParseBreak(argStr)
		case BreakCommand:
			return ParseBreak(argStr)
		case ResumeCommand:
			return ParseResume(argStr)
		case RankCommand:
			return &CommandDetails{
				CommandType: Rank,
			}, ""
		case OrderCommand:
			return ParseOrder(argStr)
		case ClearCommand, ClearShortCommand:
			return &CommandDetails{
				CommandType: Clear,
			}, ""
		default: // !席番号 or 間違いコマンド
			// "!席番号" or "/席番号" かも（`!+1` と `!-0` は席番号とみなさない）
			if number := commandToken[1:]; strings.HasPrefix(number, "+") || (strings.HasPrefix(number, "-") && strings.Trim(number, "-0") == "") {
				return &CommandDetails{CommandType: InvalidCommand}, ""
			}
			if num, err := strconv.Atoi(strings.TrimPrefix(commandToken, CommandPrefix)); err == nil {
				return ParseSeatIn(num, argStr, false)
			} else if num, err := strconv.Atoi(strings.TrimPrefix(commandToken, MemberCommandPrefix)); err == nil {
				return ParseSeatIn(num, argStr, true)
			}

			// 間違いコマンド
			return &CommandDetails{
				CommandType: InvalidCommand,
			}, ""
		}
	}
	return &CommandDetails{
		CommandType: NotCommand,
	}, ""
}

// fullWidthDigitsToHalfWidth は、全角の数字だけを半角に変換する。
func fullWidthDigitsToHalfWidth(s string) string {
	return strings.Map(func(r rune) rune {
		if '０' <= r && r <= '９' {
			return r - '０' + '0'
		}
		return r
	}, s)
}

// toLowerASCII は ASCII 英字 A-Z だけを小文字にする。
// strings.ToLower / strings.EqualFold は Kelvin 記号（U+212A）などの非 ASCII 文字を
// ASCII 英字へ畳み込むため、コマンド名の比較には使わない。
func toLowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func ReplaceEmojiCommandToText(fullString string) (string, string) {
	// コマンドの置換（オプション除く）
	emojiStrings := emojiCommandRegex.FindAllString(fullString, -1)
	for _, s := range emojiStrings {
		switch true {
		case MatchEmojiCommand(s, InZeroString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+InZeroCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, InString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+InCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, OutString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+OutCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, InfoString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+InfoCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, InfoDString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+InfoDCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, MyString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+MyCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, ChangeString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+ChangeCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, SeatString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+SeatCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, SeatDString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+SeatDCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, MoreString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+MoreCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, BreakString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+BreakCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, ResumeString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+ResumeCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, MemberInString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+MemberInCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, MemberInZeroString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+MemberInZeroCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, OrderString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+OrderCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, OrderClearString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+OrderClearCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, RankString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+RankCommand+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, WorkString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+WorkNameOptionKey+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, MinString):
			minString, err := ReplaceEmojiMinToText(s)
			if err != nil {
				return "", i18nmsg.ParseCheckOption(TimeOptionPrefix)
			}
			fullString = strings.Replace(fullString, s, HalfWidthSpace+minString, 1)
		case MatchEmojiCommand(s, ColorString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+FavoriteColorMyOptionKey+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, RankOnString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+RetiredRankMyOptionKey+HalfWidthSpace+MyOptionValueOn+HalfWidthSpace, 1)
		case MatchEmojiCommand(s, RankOffString):
			fullString = strings.Replace(fullString, s, HalfWidthSpace+RetiredRankMyOptionKey+HalfWidthSpace+MyOptionValueOff+HalfWidthSpace, 1)
		}
	}

	return fullString, ""
}

// FormatStringToParse はコマンド解析のために文字列を整形する
func FormatStringToParse(fullString string) string {
	// 全角スペースを半角に変換
	fullString = strings.ReplaceAll(fullString, FullWidthSpace, HalfWidthSpace)

	// 全角イコールを半角に変換
	fullString = strings.ReplaceAll(fullString, FullWidthEqualSign, HalfWidthEqualSign)

	// 前後のスペースをトリム
	fullString = strings.TrimSpace(fullString)

	// `！`（全角）で始まるなら半角に変換
	if strings.HasPrefix(fullString, CommandPrefixFullWidth) {
		fullString = strings.Replace(fullString, CommandPrefixFullWidth, CommandPrefix, 1)
	}
	// `／`（全角）で始まるなら半角に変換
	if strings.HasPrefix(fullString, MemberCommandPrefixFullWidth) {
		fullString = strings.Replace(fullString, MemberCommandPrefixFullWidth, MemberCommandPrefix, 1)
	}

	// `!５４` のように、`!` や `/` のすぐ後ろの席番号が全角の数字なら半角に変換する。
	// NOTE: 作業名や min などの値の全角の数字は変えない。
	fullString = leadingNumberRegex.ReplaceAllStringFunc(fullString, fullWidthDigitsToHalfWidth)

	// `!54数学` のように席番号の後の空白がなければ補う。
	// NOTE: 空白を入れて書いたときと同じ結果になるよう、空白を手がかりにするオプションの整形より先に行う。
	if seatCommand, args, ok := CutSeatCommandWithoutSpace(fullString); ok {
		fullString = seatCommand + HalfWidthSpace + args
	}

	// タブなどで区切ったオプションも読めるよう、先に空白をそろえる。
	fullString = strings.Join(strings.Fields(fullString), HalfWidthSpace)

	fullString = orderCommandEqualRegex.ReplaceAllString(fullString, OrderCommand+HalfWidthSpace)
	fullString = markWorkNameWords(fullString)

	// work=やmin=のようなオプションで=を空白に変換。
	fullString = strings.ReplaceAll(fullString, " work=", " work ")
	fullString = strings.ReplaceAll(fullString, " min=", " min ")
	fullString = strings.ReplaceAll(fullString, " order=", " order ")
	fullString = strings.ReplaceAll(fullString, " w=", " w ")
	fullString = strings.ReplaceAll(fullString, " m=", " m ")
	fullString = strings.ReplaceAll(fullString, " o=", " o ")
	fullString = strings.ReplaceAll(fullString, " work-", " work ")
	fullString = strings.ReplaceAll(fullString, " w-", " work ")
	fullString = splitHyphenOptions(fullString)
	fullString = strings.ReplaceAll(fullString, " rank=", " rank ")
	fullString = strings.ReplaceAll(fullString, " color=", " color ")

	// オプションの短縮形を正式な名前に変換する
	fullString = strings.ReplaceAll(fullString, " w ", " work ")
	fullString = strings.ReplaceAll(fullString, " m ", " min ")
	fullString = strings.ReplaceAll(fullString, " o ", " order ")

	// 複数の空白が連続する場合は1つにする
	fullString = strings.Join(strings.Fields(fullString), HalfWidthSpace)

	// `!`や`/`の隣が空白ならその空白を消す
	if strings.HasPrefix(fullString, CommandPrefix+HalfWidthSpace) {
		fullString = strings.Replace(fullString, CommandPrefix+HalfWidthSpace, CommandPrefix, 1) // NOTE: 最初の1つだけ
	}
	if strings.HasPrefix(fullString, MemberCommandPrefix+HalfWidthSpace) {
		fullString = strings.Replace(fullString, MemberCommandPrefix+HalfWidthSpace, MemberCommandPrefix, 1) // NOTE: 最初の1つだけ
	}

	return fullString
}

// markWorkNameWords は、`study in order to pass` の order のように後ろが数字でない時間・注文の語に、
// オプションではなく作業名の語として読むための印を付ける。印は ParseMinWorkOrderOptions が外す。
// 最後の語にも付ける。`order=` や `order=abc` のように `=` か `-` を付けた語には付けない。
func markWorkNameWords(s string) string {
	if !workNameCommandRegex.MatchString(s) {
		return s
	}
	words := strings.Split(s, HalfWidthSpace)
	for i, word := range words {
		if i == len(words)-1 || !numberOptionValueRegex.MatchString(words[i+1]) {
			words[i] = numberOptionNameRegex.ReplaceAllString(word, "${1}"+workNameWordMark+"${2}")
		}
	}
	return strings.Join(words, HalfWidthSpace)
}

// splitHyphenOptions は、`min-30` や `o-3` のような語の `-` を空白に変え、オプション名と値に分ける。
// 先頭の語はコマンドなので変えない。
func splitHyphenOptions(s string) string {
	words := strings.Split(s, HalfWidthSpace)
	for i, word := range words[1:] {
		if match := hyphenOptionRegex.FindStringSubmatch(word); match != nil {
			words[i+1] = match[1] + HalfWidthSpace + match[2]
		}
	}
	return strings.Join(words, HalfWidthSpace)
}

func ParseIn(argStr string, isTargetMemberSeat bool, isSeatIDSet bool, seatID int) (*CommandDetails, string) {
	fields := strings.Fields(argStr)

	options := &MinWorkOrderOption{
		IsWorkNameSet:    false,
		IsDurationMinSet: false,
	}
	var err string

	if len(fields) >= 1 {
		options, err = ParseMinWorkOrderOptions(argStr)
		if err != "" {
			return nil, err
		}
	}

	return &CommandDetails{
		CommandType: In,
		InOption: InOption{
			IsSeatIDSet:        isSeatIDSet,
			SeatID:             seatID,
			MinWorkOrderOption: options,
			IsMemberSeat:       isTargetMemberSeat,
		},
	}, ""
}

func ParseSeatIn(seatNum int, commandExcludedStr string, isMemberSeat bool) (*CommandDetails, string) {
	return ParseIn(commandExcludedStr, isMemberSeat, true, seatNum)
}

func ParseInfo(argStr string) (*CommandDetails, string) {
	fields := strings.Fields(argStr)
	showDetails := len(fields) > 0 && fields[0] == ShowDetailsOption

	return &CommandDetails{
		CommandType: Info,
		InfoOption: InfoOption{
			ShowDetails: showDetails,
		},
	}, ""
}

func ParseMy(argText string) (*CommandDetails, string) {
	options, message := ParseMyOptions(argText)
	if message != "" {
		return nil, message
	}

	return &CommandDetails{
		CommandType: My,
		MyOptions:   options,
		MyHasNoArgs: strings.TrimSpace(argText) == "",
	}, ""
}

func ParseMyOptions(argStr string) ([]MyOption, string) {
	fields := strings.Fields(argStr)

	const (
		Rank = iota
		Min
		Color
		Any
	)
	currentMode := Any

	isRetiredRankSet := false
	isDefaultStudyMinSet := false
	var defaultStudyMinValue int
	isFavoriteColorSet := false
	var favoriteColorValue string

	// NOTE: 指定済みの設定の名前は含めない。含めると、`min min 60` の 60 を捨てて、入力とは違う値で設定してしまう。
	isUnsetOptionName := func(field string) bool {
		return (field == RetiredRankMyOptionKey && !isRetiredRankSet) ||
			(field == TimeOptionKey && !isDefaultStudyMinSet) ||
			(field == FavoriteColorMyOptionKey && !isFavoriteColorSet)
	}

	for _, field := range fields {
		switch currentMode {
		case Rank:
			// 値（on/off）は使わない。ランク機能は終了しており、終了の案内だけを返す。
			switch field {
			case MyOptionValueOn, MyOptionValueOff:
				isRetiredRankSet = true
			default:
				return []MyOption{}, i18nmsg.ParseCheckOption(RetiredRankMyOptionPrefix)
			}
			currentMode = Any
			continue
		case Min:
			// 0もしくは空欄ならリセットとする。リセットは内部的には0で扱う。
			if isUnsetOptionName(field) {
				currentMode = Any
				break
			}
			if field == MyOptionValueOn || field == MyOptionValueOff {
				defaultStudyMinValue = 0
			} else {
				value, err := strconv.Atoi(field)
				if err != nil {
					return []MyOption{}, i18nmsg.ParseCheckOption(TimeOptionPrefix)
				}
				defaultStudyMinValue = value
			}
			currentMode = Any
			continue
		case Color:
			if isUnsetOptionName(field) {
				currentMode = Any
				break
			}
			favoriteColorValue = field
			currentMode = Any
			continue
		default:
			// pass
		}

		if field == RetiredRankMyOptionKey && !isRetiredRankSet {
			currentMode = Rank
		} else if field == TimeOptionKey && !isDefaultStudyMinSet {
			currentMode = Min
			isDefaultStudyMinSet = true // 空白の場合も対応（リセット）するのでここでセット
		} else if field == FavoriteColorMyOptionKey && !isFavoriteColorSet {
			currentMode = Color
			isFavoriteColorSet = true // 空白の場合も対応（リセット）するのでここでセット
		}
	}

	options := make([]MyOption, 0)

	if isRetiredRankSet {
		options = append(options, MyOption{Type: RetiredRank})
	}
	if isDefaultStudyMinSet {
		options = append(options, MyOption{
			Type:     DefaultStudyMin,
			IntValue: defaultStudyMinValue,
		})
	}
	if isFavoriteColorSet {
		options = append(options, MyOption{
			Type:        FavoriteColor,
			StringValue: favoriteColorValue,
		})
	}

	return options, ""
}

func ParseKick(argStr string, isTargetMemberSeat bool) (*CommandDetails, string) {
	fields := strings.Fields(argStr)

	var kickSeatID int
	if len(fields) >= 1 {
		num, err := strconv.Atoi(fields[0])
		if err != nil {
			return nil, i18nmsg.ParseInvalidSeatId()
		}
		kickSeatID = num
	} else {
		return nil, i18nmsg.ParseMissingSeatId()
	}

	return &CommandDetails{
		CommandType: Kick,
		KickOption: KickOption{
			SeatID:             kickSeatID,
			IsTargetMemberSeat: isTargetMemberSeat,
		},
	}, ""
}

func ParseCheck(argStr string, isTargetMemberSeat bool) (*CommandDetails, string) {
	fields := strings.Fields(argStr)

	var targetSeatID int
	if len(fields) >= 1 {
		num, err := strconv.Atoi(fields[0])
		if err != nil {
			return nil, i18nmsg.ParseInvalidSeatId()
		}
		targetSeatID = num
	} else {
		return nil, i18nmsg.ParseMissingSeatId()
	}

	return &CommandDetails{
		CommandType: Check,
		CheckOption: CheckOption{
			SeatID:             targetSeatID,
			IsTargetMemberSeat: isTargetMemberSeat,
		},
	}, ""
}

func ParseBlock(argStr string, isTargetMemberSeat bool) (*CommandDetails, string) {
	fields := strings.Fields(argStr)

	var targetSeatID int
	if len(fields) >= 1 {
		num, err := strconv.Atoi(fields[0])
		if err != nil {
			return nil, i18nmsg.ParseInvalidSeatId()
		}
		targetSeatID = num
	} else {
		return nil, i18nmsg.ParseMissingSeatId()
	}

	return &CommandDetails{
		CommandType: Block,
		BlockOption: BlockOption{
			SeatID:             targetSeatID,
			IsTargetMemberSeat: isTargetMemberSeat,
		},
	}, ""
}

func ParseReport(fullString string) (*CommandDetails, string) {
	fields := strings.Fields(fullString)

	var reportMessage string
	if len(fields) == 1 {
		return nil, i18nmsg.ParseMissingMessage(ReportCommand)
	} else { // len(slice) > 1
		reportMessage = fullString
	}

	return &CommandDetails{
		CommandType: Report,
		ReportOption: ReportOption{
			Message: reportMessage,
		},
	}, ""
}

func ParseChange(argStr string) (*CommandDetails, string) {
	// 追加オプションチェック
	fields := strings.Fields(argStr)
	if len(fields) == 0 {
		return nil, i18nmsg.ParseInvalidOption()
	}
	options, message := ParseMinWorkOrderOptions(argStr)
	if message != "" {
		return nil, message
	}

	return &CommandDetails{
		CommandType:  Change,
		ChangeOption: *options,
	}, ""
}

func ParseSeat(argStr string) (*CommandDetails, string) {
	fields := strings.Fields(argStr)
	showDetails := len(fields) > 0 && fields[0] == ShowDetailsOption

	return &CommandDetails{
		CommandType: Seat,
		SeatOption: SeatOption{
			ShowDetails: showDetails,
		},
	}, ""
}

func ParseMore(argStr string) (*CommandDetails, string) {
	fields := strings.Fields(argStr)

	if len(fields) == 0 || (len(fields) == 1 && fields[0] == "") {
		return &CommandDetails{
			CommandType: More,
			MoreOption: MoreOption{
				IsDurationMinSet: false,
			},
		}, ""
	}

	var durationMin int
	if len(fields) >= 2 {
		if fields[0] == TimeOptionKey {
			value, err := strconv.Atoi(fields[1])
			if err != nil {
				return nil, i18nmsg.ParseInvalidOption()
			}
			durationMin = value
		} else {
			value, err := strconv.Atoi(fields[0])
			if err != nil {
				return nil, i18nmsg.ParseInvalidOption()
			}
			durationMin = value
		}
	} else if len(fields) == 1 {
		if fields[0] == TimeOptionKey {
			return nil, i18nmsg.ParseCheckOption(TimeOptionPrefix)
		}
		value, err := strconv.Atoi(fields[0])
		if err != nil {
			return nil, i18nmsg.ParseInvalidOption()
		}
		durationMin = value
	} else {
		return nil, i18nmsg.ParseMissingMoreOption()
	}

	return &CommandDetails{
		CommandType: More,
		MoreOption: MoreOption{
			IsDurationMinSet: true,
			DurationMin:      durationMin,
		},
	}, ""
}

func ParseBreak(argStr string) (*CommandDetails, string) {
	fields := strings.Fields(argStr)
	option := BreakOption{}

	if len(fields) == 0 {
		return &CommandDetails{
			CommandType: Break,
			BreakOption: option,
		}, ""
	}

	var durationMin int
	if fields[0] == TimeOptionKey {
		if len(fields) != 2 {
			return nil, i18nmsg.ParseCheckOption(TimeOptionPrefix)
		}
		value, err := strconv.Atoi(fields[1])
		if err != nil {
			return nil, i18nmsg.ParseCheckOption(TimeOptionPrefix)
		}
		durationMin = value
	} else {
		// NOTE: `!break 10` は `!break min=10` と同じ。数字のあとに別の語が続く場合は、
		// どれが休憩時間か推測せずエラーにする（workなど休憩で使えないオプションもここで弾く）。
		if len(fields) != 1 {
			return nil, i18nmsg.ParseInvalidOption()
		}
		value, err := strconv.Atoi(fields[0])
		if err != nil {
			return nil, i18nmsg.ParseInvalidOption()
		}
		durationMin = value
	}
	option.IsDurationMinSet = true
	option.DurationMin = durationMin

	return &CommandDetails{
		CommandType: Break,
		BreakOption: option,
	}, ""
}

func ParseResume(argStr string) (*CommandDetails, string) {
	// 作業名
	option := ParseWorkNameOption(argStr)

	return &CommandDetails{
		CommandType:  Resume,
		ResumeOption: option,
	}, ""
}

func ParseOrder(argStr string) (*CommandDetails, string) {
	// NOTE: オプションは番号か文字列のどちらかのみ

	option, errMessage := ParseOrderOption(argStr)
	if errMessage != "" {
		return nil, errMessage
	}

	return &CommandDetails{
		CommandType: Order,
		OrderOption: *option,
	}, ""
}

func ParseOrderOption(argStr string) (*OrderOption, string) {
	fields := strings.Fields(argStr)
	if len(fields) == 0 {
		return nil, i18nmsg.ParseInvalidOption()
	}
	if len(fields) == 1 && fields[0] == "" {
		return nil, i18nmsg.ParseInvalidOption()
	}

	// cancel flag?
	if fields[0] == OrderClearOption {
		return &OrderOption{
			ClearFlag: true,
		}, ""
	}

	num, err := strconv.Atoi(fields[0])
	if err != nil {
		return nil, i18nmsg.ParseInvalidOption()
	}

	return &OrderOption{
		IntValue: num,
	}, ""
}

func ParseWorkNameOption(argText string) WorkNameOption {
	argText = strings.TrimSpace(argText)

	fields := strings.Fields(argText)
	if len(fields) == 0 {
		return WorkNameOption{
			IsWorkNameSet: false,
		}
	}
	if len(fields) == 1 && fields[0] == "" {
		return WorkNameOption{
			IsWorkNameSet: false,
		}
	}

	// `workshop` のような作業名を途中で切らないよう、最初の語が work か w そのもののときだけオプション名として外す。
	workName := argText
	if isWorkNameOptionKey(fields[0]) {
		workName = strings.TrimSpace(strings.TrimPrefix(argText, fields[0]))
	}

	return WorkNameOption{
		IsWorkNameSet: true,
		WorkName:      workName,
	}
}

// isWorkNameOptionKey は、作業名のオプション名かを返す。
// NOTE: 後ろに語が続く w は整形で work に変わるため、w のまま届くのは最後の語（`!change w`）か、`w w` の2つ目。
func isWorkNameOptionKey(field string) bool {
	return field == WorkNameOptionKey || field == WorkNameShortOptionKey
}

func ParseMinWorkOrderOptions(argStr string) (*MinWorkOrderOption, string) {
	options, invalidOption := parseMinWorkOrderOptions(argStr)
	if invalidOption != "" {
		return nil, i18nmsg.ParseCheckOption(invalidOption)
	}
	return options, ""
}

// InvalidEntryOption は、入室のコマンド（`!in`・`/in`・`!54` など）の値を読めない発言で、読めなかったオプション（`min=` か `order=`）を返す。
// 入室のコマンドでない発言と、値を読める発言では空文字を返す。isMember は ParseCommand と同じ。
func InvalidEntryOption(fullString string, isMember bool) string {
	if isMember {
		var message string
		fullString, message = ReplaceEmojiCommandToText(fullString)
		if message != "" {
			return ""
		}
	}
	command, args, _ := strings.Cut(FormatStringToParse(fullString), HalfWidthSpace)
	if details, _ := ParseCommand(command, false); details == nil || details.CommandType != In {
		return ""
	}
	_, invalidOption := parseMinWorkOrderOptions(args)
	return invalidOption
}

// parseMinWorkOrderOptions は、値を読めないオプションがあれば、そのオプションの名前を invalidOption に返す。
func parseMinWorkOrderOptions(argStr string) (_ *MinWorkOrderOption, invalidOption string) {
	var options MinWorkOrderOption

	const (
		Min = iota
		Order
		Any
		Work
	)

	currentMode := Any // NOTE: 作業内容はオプションwork明示なしもあるので、初期値はWork
	for _, field := range strings.Fields(argStr) {
		switch currentMode {
		case Min:
			value, err := strconv.Atoi(field)
			if err != nil {
				return nil, TimeOptionPrefix
			}
			options.DurationMin = value
			options.IsDurationMinSet = true
			currentMode = Any
			continue
		case Order:
			value, err := strconv.Atoi(field)
			if err != nil {
				return nil, OrderOptionPrefix
			}
			options.OrderNum = value
			options.IsOrderSet = true
			currentMode = Any
			continue
		case Work:
			if field == TimeOptionKey || field == OrderOptionKey {
				currentMode = Any
			} else {
				options.WorkName += field + HalfWidthSpace
				continue
			}
		default:
			// pass
		}

		if field == TimeOptionKey && !options.IsDurationMinSet {
			currentMode = Min
		} else if field == OrderOptionKey && !options.IsOrderSet {
			currentMode = Order
		} else if isWorkNameOptionKey(field) && !options.IsWorkNameSet {
			currentMode = Work
			options.IsWorkNameSet = true // リセット（空文字）の場合もあるので、ここでセット
		} else if !options.IsWorkNameSet {
			currentMode = Work
			options.IsWorkNameSet = true
			options.WorkName += field + HalfWidthSpace
		}
	}

	options.WorkName = strings.TrimSpace(strings.ReplaceAll(options.WorkName, workNameWordMark, ""))

	return &options, ""
}

// ReplaceEmojiMinToText は"min="や"min=360"の絵文字をテキストに変換する。
func ReplaceEmojiMinToText(emojiString string) (string, error) {
	tmp := strings.TrimPrefix(emojiString, EmojiCommandPrefix) // ex. "360Min0:"
	loc := emojiMinRegex.FindStringIndex(tmp)
	if len(loc) != 2 {
		return "", errors.New("invalid emoji min string. tmp=" + tmp)
	}
	numString := tmp[:loc[0]] // ex. "360"
	if numString != "" {      // "min=xxx" emoji -> "min xxx"
		num, err := strconv.Atoi(numString)
		if err != nil {
			return "", fmt.Errorf("parse emoji minutes: %w", err)
		}
		return TimeOptionKey + HalfWidthSpace + strconv.Itoa(num) + HalfWidthSpace, nil
	}
	// "min=" emoji -> "min "
	return TimeOptionPrefix + HalfWidthSpace, nil
}
