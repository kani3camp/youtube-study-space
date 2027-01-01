package presenter

import (
	"strings"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/usecase"
)

// BuildInMessage は、InMessageTexts の部品を区切りなしでつないだ日本語の本文と、初回案内を返す。
func BuildInMessage(res usecase.Result, displayName string) (message, outHint string) {
	body, hint := InMessageTexts(res, displayName)
	m := &i18nmsg.Messages{}
	var builder strings.Builder
	for _, text := range body {
		builder.WriteString(text(m))
	}
	if hint != nil {
		outHint = hint(m)
	}
	return builder.String(), outHint
}

// InMessageTexts は、投稿の境界で退室コマンドを切らずに済むよう、本文の部品と初回案内を分けて返す。初回案内がなければ outHint は nil。
// 作業名が空（空白のみを含む）のときは、作業内容を含まない専用の文言を使い、空の引用符を出さない。
func InMessageTexts(res usecase.Result, displayName string) (body []Text, outHint Text) {
	var orders []Text
	for _, event := range res.Events {
		switch e := event.(type) {
		case usecase.OrderLimitExceeded:
			orders = append(orders, func(m *i18nmsg.Messages) string { return m.CommandInTooManyOrders(e.MaxDailyOrderCount) })
		case usecase.MenuOrdered:
			orders = append(orders, func(m *i18nmsg.Messages) string { return m.CommandInOrdered(e.MenuName, e.CountAfter) })
		case usecase.SeatMoved:
			body = append(body, func(m *i18nmsg.Messages) string {
				prevSeat := SeatIDStrIn(m, e.FromSeatID, e.FromIsMemberSeat)
				nextSeat := SeatIDStrIn(m, e.ToSeatID, e.ToIsMemberSeat)
				if workName := strings.TrimSpace(e.WorkName); workName != "" {
					return m.CommandInSeatMove(displayName, workName, prevSeat, nextSeat, e.WorkedTimeSec/60, e.UntilExitMin)
				}
				return m.CommandInSeatMoveNoWork(displayName, prevSeat, nextSeat, e.WorkedTimeSec/60, e.UntilExitMin)
			})
		case usecase.SeatEntered:
			body = append(body, func(m *i18nmsg.Messages) string {
				seat := SeatIDStrIn(m, e.SeatID, e.IsMemberSeat)
				if workName := strings.TrimSpace(e.WorkName); workName != "" {
					return m.CommandInStart(displayName, workName, e.UntilExitMin, seat)
				}
				return m.CommandInStartNoWork(displayName, e.UntilExitMin, seat)
			})
			if e.IsFirstEntry {
				outHint = func(m *i18nmsg.Messages) string { return m.CommandInFirstEntryOutHint(utils.OutCommand) }
			}
		}
	}
	return append(body, orders...), outHint
}
