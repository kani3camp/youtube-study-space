package presenter

import (
	"strings"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/workspaceapp/usecase"
)

// BuildInMessage converts In usecase result events into a localized response message.
// 作業名が空（空白のみを含む）のときは、作業内容を含まない専用の文言を使い、空の引用符を出さない。
func BuildInMessage(res usecase.Result, displayName string) string {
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
			rpEarned := ""
			if e.RankVisible && e.AddedRP != 0 {
				rpEarned = i18nmsg.CommandRpEarned(e.AddedRP)
			}
			prevSeat := SeatIDStr(e.FromSeatID, e.FromIsMemberSeat)
			nextSeat := SeatIDStr(e.ToSeatID, e.ToIsMemberSeat)
			if workName := strings.TrimSpace(e.WorkName); workName != "" {
				builder.WriteString(i18nmsg.CommandInSeatMove(displayName, workName, prevSeat, nextSeat, e.WorkedTimeSec/60, rpEarned, e.UntilExitMin))
			} else {
				builder.WriteString(i18nmsg.CommandInSeatMoveNoWork(displayName, prevSeat, nextSeat, e.WorkedTimeSec/60, rpEarned, e.UntilExitMin))
			}
		case usecase.SeatEntered:
			seat := SeatIDStr(e.SeatID, e.IsMemberSeat)
			if workName := strings.TrimSpace(e.WorkName); workName != "" {
				builder.WriteString(i18nmsg.CommandInStart(displayName, workName, e.UntilExitMin, seat))
			} else {
				builder.WriteString(i18nmsg.CommandInStartNoWork(displayName, e.UntilExitMin, seat))
			}
		}
	}
	builder.WriteString(order.String())
	return builder.String()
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
