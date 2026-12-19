package presenter

import (
	"strings"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/usecase"
)

// BuildInMessage converts In usecase result events into a localized response message.
// 作業名が空（空白のみを含む）のときは、作業内容を含まない専用の文言を使い、空の引用符を出さない。
func BuildInMessage(res usecase.Result, displayName string) string {
	var builder strings.Builder
	var order strings.Builder
	var outHint string
	for _, event := range res.Events {
		switch e := event.(type) {
		case usecase.OrderLimitExceeded:
			order.WriteString(i18nmsg.CommandInTooManyOrders(e.MaxDailyOrderCount))
		case usecase.MenuOrdered:
			order.WriteString(i18nmsg.CommandInOrdered(e.MenuName, e.CountAfter))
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
	builder.WriteString(outHint)
	return builder.String()
}
