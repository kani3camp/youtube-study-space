package usecase

// Package usecase contains event types that describe the outcomes of
// workspace application commands. Handlers accumulate these events inside
// transactions while mutating state, and the presenter layer formats the
// resulting list of events into localized user-visible messages outside the
// transaction. This decouples write-path side effects from message rendering
// and preserves existing reply ordering semantics.

// Event is a marker interface for usecase events.
// Handlers accumulate these during state changes; presenters render them.
type Event interface{ isEvent() }

// SeatMoved represents that a user moved seats.
type SeatMoved struct {
	FromSeatID       int
	FromIsMemberSeat bool
	ToSeatID         int
	ToIsMemberSeat   bool
	WorkName         string
	WorkedTimeSec    int
	UntilExitMin     int
}

func (SeatMoved) isEvent() {}

// SeatEntered represents that a user entered a seat.
type SeatEntered struct {
	SeatID       int
	IsMemberSeat bool
	WorkName     string
	UntilExitMin int
	IsFirstEntry bool // これまで一度も入室したことがない利用者の入室
}

func (SeatEntered) isEvent() {}

// MenuOrdered represents that a user ordered a menu item.
type MenuOrdered struct {
	MenuName   string
	CountAfter int64
}

func (MenuOrdered) isEvent() {}

// OrderLimitExceeded represents that order count exceeded the daily limit.
type OrderLimitExceeded struct {
	MaxDailyOrderCount int
}

func (OrderLimitExceeded) isEvent() {}

// MenuUnavailableReason は、注文を受け付けられなかった理由。
type MenuUnavailableReason int

const (
	// MenuEnded は、一覧にある番号だが販売を終了している。
	MenuEnded MenuUnavailableReason = iota + 1
	// MenuNotFound は、一覧にない番号。
	MenuNotFound
	// MenuCatalogNotLoaded は、メニューの一覧をまだ一度も読めていない。
	MenuCatalogNotLoaded
)

// MenuUnavailable represents that the ordered menu number cannot be ordered.
// 注文履歴は作らず、注文回数にも数えない。!in の入室など、ほかの処理は成功させたうえで案内する。
type MenuUnavailable struct {
	Reason MenuUnavailableReason
	Number int
	// MenuName は Reason が MenuEnded のときの品名。
	MenuName string
}

func (MenuUnavailable) isEvent() {}

// ============ Change usecase events ============
// These events are used by the Change handler to describe state changes
// or rejections, and then formatted by presenter/change.go outside the tx.

type ChangeUpdatedWork struct {
	WorkName     string
	SeatID       int
	IsMemberSeat bool
}

func (ChangeUpdatedWork) isEvent() {}

type ChangeWorkDurationRejectedBefore struct {
	RequestedMin             int
	RealtimeEntryDurationMin int
	RemainingWorkMin         int
}

func (ChangeWorkDurationRejectedBefore) isEvent() {}

type ChangeWorkDurationRejectedAfter struct {
	MaxWorkTimeMin           int
	RealtimeEntryDurationMin int
	RemainingWorkMin         int
}

func (ChangeWorkDurationRejectedAfter) isEvent() {}

type ChangeWorkDurationUpdated struct {
	RequestedMin             int
	RealtimeEntryDurationMin int
	RemainingWorkMin         int
}

func (ChangeWorkDurationUpdated) isEvent() {}

type ChangeBreakDurationRejectedBefore struct {
	RequestedMin             int
	RealtimeBreakDurationMin int
	RemainingBreakMin        int
}

func (ChangeBreakDurationRejectedBefore) isEvent() {}

// ChangeBreakDurationRejectedAfter は、休憩の終了予定が自動退室予定（Until）を超えるため
// 休憩時間の変更だけを見送ったことを表す。
type ChangeBreakDurationRejectedAfter struct {
	MaxBreakDurationMin int
	RemainingWorkMin    int
}

func (ChangeBreakDurationRejectedAfter) isEvent() {}

// ChangeBreakDurationRejectedExitNear は、自動退室予定（Until）が近く、
// 指定できる休憩時間がないため休憩時間の変更だけを見送ったことを表す。
type ChangeBreakDurationRejectedExitNear struct {
	RemainingWorkMin int
}

func (ChangeBreakDurationRejectedExitNear) isEvent() {}

type ChangeBreakDurationUpdated struct {
	RequestedMin             int
	RealtimeBreakDurationMin int
	RemainingBreakMin        int
}

func (ChangeBreakDurationUpdated) isEvent() {}

// ChangeValidationError represents a validation error occurred in Change usecase (message already localized).
type ChangeValidationError struct {
	Message string
}

func (ChangeValidationError) isEvent() {}

// ============ More usecase events ============
// Events produced by the More handler.

type MoreEnterOnly struct{}

func (MoreEnterOnly) isEvent() {}

type MoreMaxWork struct {
	MaxWorkTimeMin int
}

func (MoreMaxWork) isEvent() {}

type MoreWorkExtended struct {
	AddedMin int
}

func (MoreWorkExtended) isEvent() {}

type MoreMaxBreak struct {
	MaxBreakDurationMin int
}

func (MoreMaxBreak) isEvent() {}

type MoreBreakExtended struct {
	AddedMin          int
	RemainingBreakMin int
}

func (MoreBreakExtended) isEvent() {}

type MoreSummary struct {
	RealtimeEnteredMin    int
	RemainingUntilExitMin int
}

func (MoreSummary) isEvent() {}

// ============ Break usecase events ============
// BreakStarted represents that a break is successfully started.
type BreakStarted struct {
	SeatID       int
	IsMemberSeat bool
	DurationMin  int
}

func (BreakStarted) isEvent() {}

type BreakEnterOnly struct{}

func (BreakEnterOnly) isEvent() {}

type BreakWorkOnly struct{}

func (BreakWorkOnly) isEvent() {}

type BreakWarn struct {
	MinBreakIntervalMin int
	CurrentWorkedMin    int
}

func (BreakWarn) isEvent() {}

// ============ Resume usecase events ============

type ResumeEnterOnly struct{}

func (ResumeEnterOnly) isEvent() {}

type ResumeBreakOnly struct{}

func (ResumeBreakOnly) isEvent() {}

// ResumeExitDue は、自動退室予定に達しているため作業を再開しなかったことを表す。
type ResumeExitDue struct {
	CanReenterMemberSeat bool // メンバー限定席に座っていて、今もメンバー限定席に入れるか
}

func (ResumeExitDue) isEvent() {}

type ResumeStarted struct {
	SeatID                int
	IsMemberSeat          bool
	RemainingUntilExitMin int
}

func (ResumeStarted) isEvent() {}

// ============ Order usecase events ============
type OrderEnterOnly struct{}

func (OrderEnterOnly) isEvent() {}

type OrderTooMany struct {
	MaxDailyOrderCount int
}

func (OrderTooMany) isEvent() {}

type OrderCleared struct{}

func (OrderCleared) isEvent() {}

type OrderOrdered struct {
	MenuName   string
	CountAfter int64
}

func (OrderOrdered) isEvent() {}

// ============ Clear usecase events ============
type ClearEnterOnly struct{}

func (ClearEnterOnly) isEvent() {}

type ClearWork struct {
	SeatID       int
	IsMemberSeat bool
}

func (ClearWork) isEvent() {}

// Result aggregates events produced by a usecase execution.
type Result struct {
	Events []Event
}

// Add appends an event to the result.
func (r *Result) Add(e Event) {
	r.Events = append(r.Events, e)
}
