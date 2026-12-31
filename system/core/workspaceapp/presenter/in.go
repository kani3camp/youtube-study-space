package presenter

import (
	"strings"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/usecase"
)

// BuildInMessage は、投稿の境界で退室コマンドを切らずに済むよう、本文と初回案内を分けて返す。
// 作業名が空（空白のみを含む）のときは、作業内容を含まない専用の文言を使い、空の引用符を出さない。
func BuildInMessage(res usecase.Result, displayName string) (message, outHint string) {
	var builder strings.Builder
	var order strings.Builder
	for _, event := range res.Events {
		switch e := event.(type) {
		case usecase.OrderLimitExceeded:
			order.WriteString(i18nmsg.CommandInTooManyOrders(e.MaxDailyOrderCount))
		case usecase.MenuOrdered:
			order.WriteString(i18nmsg.CommandInOrdered(e.MenuName, e.CountAfter))
		case usecase.MenuUnavailable:
			order.WriteString(buildInMenuUnavailable(e))
		case usecase.SeatMoved:
			prevSeat := SeatIDStr(e.FromSeatID, e.FromIsMemberSeat)
			nextSeat := SeatIDStr(e.ToSeatID, e.ToIsMemberSeat)
			if workName := strings.TrimSpace(e.WorkName); workName != "" {
				builder.WriteString(i18nmsg.CommandInSeatMove(displayName, workName, prevSeat, nextSeat, e.WorkedTimeSec/60, e.UntilExitMin))
			} else {
				builder.WriteString(i18nmsg.CommandInSeatMoveNoWork(displayName, prevSeat, nextSeat, e.WorkedTimeSec/60, e.UntilExitMin))
			}
		case usecase.SeatEntered:
			seat := SeatIDStr(e.SeatID, e.IsMemberSeat)
			if workName := strings.TrimSpace(e.WorkName); workName != "" {
				builder.WriteString(i18nmsg.CommandInStart(displayName, workName, e.UntilExitMin, seat))
			} else {
				builder.WriteString(i18nmsg.CommandInStartNoWork(displayName, e.UntilExitMin, seat))
			}
			if e.IsFirstEntry {
				outHint = i18nmsg.CommandInFirstEntryOutHint(utils.OutCommand)
			}
		}
	}
	builder.WriteString(order.String())
	return builder.String(), outHint
}

func buildInMenuUnavailable(e usecase.MenuUnavailable) string {
	switch e.Reason {
	case usecase.MenuEnded:
		return i18nmsg.CommandInMenuEnded(e.Number, e.MenuName)
	case usecase.MenuNotFound:
		return i18nmsg.CommandInMenuNotFound(e.Number)
	case usecase.MenuCatalogNotLoaded:
		return i18nmsg.CommandInMenuNotLoaded()
	}
	return ""
}

// SeatUnavailable は、指定した番号の席が使用中か存在しないときの返信を返す。
// isMemberSeat は指定した席の種類、isInRoom は本人がすでに席に座っているか。
func SeatUnavailable(userDisplayName string, isMemberSeat, isInRoom bool) string {
	if isInRoom {
		return i18nmsg.CommandInMoveNoSeat(userDisplayName, inZeroCommandFor(isMemberSeat))
	}
	return i18nmsg.CommandInNoSeat(userDisplayName, InCommandFor(isMemberSeat))
}

// SeatLimited は、指定した番号の席が長時間入室制限で使えないときの返信を返す。引数は SeatUnavailable と同じ。
func SeatLimited(userDisplayName string, isMemberSeat, isInRoom bool) string {
	if isInRoom {
		return i18nmsg.CommandInMoveNoAvailability(userDisplayName, inZeroCommandFor(isMemberSeat))
	}
	return i18nmsg.CommandInNoAvailability(userDisplayName, InCommandFor(isMemberSeat))
}
