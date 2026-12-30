package utils

const (
	CommandPrefix                = "!"
	CommandPrefixFullWidth       = "！"
	MemberCommandPrefix          = "/"
	MemberCommandPrefixFullWidth = "／"

	InCommand         = "!in"
	InZeroCommand     = "!0"
	OutCommand        = "!out"
	InfoCommand       = "!info"
	InfoDCommand      = "!info d"
	MyCommand         = "!my"
	ChangeCommand     = "!change"
	SeatCommand       = "!seat"
	SeatDCommand      = "!seat d"
	ReportCommand     = "!report"
	MoreCommand       = "!more"
	OkawariCommand    = "!okawari"
	RankCommand       = "!rank" // 終了済み。終了の案内だけを返す（RetiredRank を参照）
	BreakCommand      = "!break"
	RestCommand       = "!rest"
	ChillCommand      = "!chill"
	ResumeCommand     = "!resume"
	OrderCommand      = "!order"
	OrderClearCommand = "!order -"
	WorkCommand       = "!work"
	WorkShortCommand  = "!w"
	ClearCommand      = "!clear"
	ClearShortCommand = "!clr"

	KickCommand  = "!kick"
	CheckCommand = "!check"
	BlockCommand = "!block"

	MemberInCommand        = "/in"
	MemberInZeroCommand    = "/0"
	MemberWorkCommand      = "/work"
	MemberWorkShortCommand = "/w"

	MemberKickCommand  = "/kick"
	MemberCheckCommand = "/check"
	MemberBlockCommand = "/block"

	EmojiSide          = ":"
	EmojiCommandPrefix = EmojiSide + "_command"
	InString           = "In"
	InZeroString       = "InZero"
	OutString          = "Out"
	InfoString         = "Info"
	InfoDString        = "InfoD"
	MyString           = "My"
	ChangeString       = "Change"
	SeatString         = "Seat"
	SeatDString        = "SeatD"
	MoreString         = "More"
	BreakString        = "Break"
	ResumeString       = "Resume"
	RankString         = "Rank" // 終了済み（RankOn・RankOff も同じ）
	WorkString         = "Work"
	MinString          = "Min"
	ColorString        = "Color"
	RankOnString       = "RankOn"
	RankOffString      = "RankOff"
	MemberInString     = "MemberIn"
	MemberInZeroString = "メInZero0" // NOTE: 10文字制限のため、"Member"を"メ"で表現。
	OrderString        = "Order"
	OrderClearString   = "OrderClr"

	WorkNameOptionKey      = "work"
	WorkNameShortOptionKey = "w"

	TimeOptionPrefix = "min="
	TimeOptionKey    = "min"

	OrderOptionPrefix = "order="
	OrderOptionKey    = "order"

	ShowDetailsOption = "d"
	OrderClearOption  = "-"

	// 終了したランク表示の設定（!my rank on/off）の語。ランク機能の終了案内を止めるときに、RetiredRank で始まる名前を使う箇所と一緒に外す。
	RetiredRankMyOptionPrefix = "rank="
	RetiredRankMyOptionKey    = "rank"

	// MyOptionValueOn / MyOptionValueOff は !my のオプションの値の語。
	// !my rank on/off と !my min on/off（作業時間のリセット）が共有する。
	MyOptionValueOn  = "on"
	MyOptionValueOff = "off"

	FavoriteColorMyOptionPrefix = "color="
	FavoriteColorMyOptionKey    = "color"

	FullWidthSpace     = "　"
	HalfWidthSpace     = " "
	FullWidthEqualSign = "＝"
	HalfWidthEqualSign = "="
)

type EmojiElement int
