package presenter

import (
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/workspaceapp/usecase"
)

// BuildOrderMessage converts Order events into a localized response.
// Namespace: command-order
func BuildOrderMessage(res usecase.Result, displayName string) string {
	msg := ""
	for _, event := range res.Events {
		switch e := event.(type) {
		case usecase.OrderEnterOnly:
			msg += i18nmsg.CommonSir(displayName) + i18nmsg.CommandEnterOnly()
		case usecase.OrderTooMany:
			msg += i18nmsg.CommandOrderTooManyOrders(displayName, e.MaxDailyOrderCount)
		case usecase.OrderCleared:
			msg += i18nmsg.CommandOrderCleared(displayName)
		case usecase.OrderOrdered:
			msg += i18nmsg.CommandOrderOrdered(displayName, e.MenuName, e.CountAfter)
		case usecase.MenuUnavailable:
			msg += buildOrderMenuUnavailable(e, displayName)
		}
	}
	return msg
}

func buildOrderMenuUnavailable(e usecase.MenuUnavailable, displayName string) string {
	switch e.Reason {
	case usecase.MenuEnded:
		return i18nmsg.CommandOrderMenuEnded(displayName, e.Number, e.MenuName)
	case usecase.MenuNotFound:
		return i18nmsg.CommandOrderMenuNotFound(displayName, e.Number)
	case usecase.MenuCatalogNotLoaded:
		return i18nmsg.CommandOrderMenuNotLoaded(displayName)
	}
	return ""
}
