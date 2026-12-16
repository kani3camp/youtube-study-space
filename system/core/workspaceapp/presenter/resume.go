package presenter

import (
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/usecase"
)

// BuildResumeMessage converts Resume events into a localized response.
// Namespace: command-resume
func BuildResumeMessage(res usecase.Result, displayName string) string {
	msg := ""
	for _, event := range res.Events {
		switch e := event.(type) {
		case usecase.ResumeEnterOnly:
			msg += i18nmsg.CommonSir(displayName) + i18nmsg.CommandEnterOnly()
		case usecase.ResumeBreakOnly:
			msg += i18nmsg.CommandResumeBreakOnly(displayName)
		case usecase.ResumeExitDue:
			msg += i18nmsg.CommandResumeExitDue(displayName, utils.InCommand)
		case usecase.ResumeStarted:
			seat := SeatIDStr(e.SeatID, e.IsMemberSeat)
			msg += i18nmsg.CommandResumeWork(displayName, seat, e.RemainingUntilExitMin)
		}
	}
	return msg
}
