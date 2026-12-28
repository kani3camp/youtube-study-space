package utils

type CommandDetails struct {
	CommandType  CommandType
	InOption     InOption
	InfoOption   InfoOption
	MyOptions    []MyOption
	MyHasNoArgs  bool // 項目を何も付けない「!my」。知らない項目だけを付けたものは含めない
	SeatOption   SeatOption
	KickOption   KickOption
	CheckOption  CheckOption
	BlockOption  BlockOption
	ReportOption ReportOption
	ChangeOption MinWorkOrderOption
	MoreOption   MoreOption
	BreakOption  BreakOption
	ResumeOption WorkNameOption
	OrderOption  OrderOption
}

type CommandType uint

const (
	NotCommand CommandType = iota
	InvalidCommand
	In     // !in or /in or !{seat No.} or /{seat No.}
	Out    // !out
	Info   // !info
	My     // !my
	Change // !change
	Seat   // !seat
	Report // !report
	Kick   // !kick
	Check  // !check
	Block  // !block
	More   // !more
	Rank   // !rank（終了済み。終了の案内だけを返す。RetiredRank を参照）
	Break  // !break
	Resume // !resume
	Order
	Clear
	MyPage // !app, !mypage, !page, !my page（MYPAGE_PUBLIC_ENTRY_URL が有効なときだけ解析する）
)

type InfoOption struct {
	ShowDetails bool
}

type MyOptionType uint

const (
	// RetiredRank は終了したランク表示の設定（!my rank on/off）。値は使わず、終了の案内だけを返す。
	RetiredRank MyOptionType = iota
	DefaultStudyMin
	FavoriteColor
)

type InOption struct {
	IsSeatIDSet        bool
	SeatID             int
	MinWorkOrderOption *MinWorkOrderOption
	IsMemberSeat       bool
}

type MyOption struct {
	Type        MyOptionType
	IntValue    int
	BoolValue   bool
	StringValue string
}

type SeatOption struct {
	ShowDetails bool
}

type KickOption struct {
	SeatID             int
	IsTargetMemberSeat bool
}

type CheckOption struct {
	SeatID             int
	IsTargetMemberSeat bool
}

type BlockOption struct {
	SeatID             int
	IsTargetMemberSeat bool
}

type ReportOption struct {
	Message string
}

type MoreOption struct {
	IsDurationMinSet bool
	DurationMin      int
}

type BreakOption struct {
	IsDurationMinSet bool
	DurationMin      int
}

type WorkNameOption struct {
	IsWorkNameSet bool
	WorkName      string
}

type MinWorkOrderOption struct {
	IsWorkNameSet    bool
	IsDurationMinSet bool
	IsOrderSet       bool
	WorkName         string
	DurationMin      int
	OrderNum         int
}

type OrderOption struct {
	IntValue  int
	ClearFlag bool
}

func (o *MinWorkOrderOption) NumOptionsSet() int {
	return NumTrue(o.IsWorkNameSet, o.IsDurationMinSet)
}
