package presenter

import (
	"strings"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/workspaceapp/usecase"
)

// BuildChangeMessage converts Change usecase events into a localized response.
func BuildChangeMessage(res usecase.Result, displayName string) string {
	var builder strings.Builder
	builder.WriteString(i18nmsg.CommonSir(displayName))
	for _, event := range res.Events {
		switch e := event.(type) {
		case usecase.ChangeValidationError:
			builder.WriteString(e.Message)
		case usecase.ChangeUpdatedWork:
			seat := SeatIDStr(e.SeatID, e.IsMemberSeat)
			builder.WriteString(WorkNameChanged(e.WorkName, seat))
		case usecase.ChangeWorkDurationRejectedBefore:
			builder.WriteString(i18nmsg.CommandChangeWorkDurationBefore(e.RequestedMin, e.RealtimeEntryDurationMin, e.RemainingWorkMin))
		case usecase.ChangeWorkDurationRejectedAfter:
			builder.WriteString(i18nmsg.CommandChangeWorkDurationAfter(e.MaxWorkTimeMin, e.RealtimeEntryDurationMin, e.RemainingWorkMin))
		case usecase.ChangeWorkDurationUpdated:
			builder.WriteString(i18nmsg.CommandChangeWorkDuration(e.RequestedMin, e.RealtimeEntryDurationMin, e.RemainingWorkMin))
		case usecase.ChangeBreakDurationRejectedBefore:
			builder.WriteString(i18nmsg.CommandChangeBreakDurationBefore(e.RequestedMin, e.RealtimeBreakDurationMin, e.RemainingBreakMin))
		case usecase.ChangeBreakDurationRejectedAfter:
			builder.WriteString(i18nmsg.CommandChangeBreakDurationAfter(e.MaxBreakDurationMin, e.RemainingWorkMin))
		case usecase.ChangeBreakDurationRejectedExitNear:
			builder.WriteString(i18nmsg.CommandChangeBreakDurationExitNear(e.RemainingWorkMin))
		case usecase.ChangeBreakDurationUpdated:
			builder.WriteString(i18nmsg.CommandChangeBreakDuration(e.RequestedMin, e.RealtimeBreakDurationMin, e.RemainingBreakMin))
		}
	}
	return builder.String()
}

// WorkNameChanged は作業名を変えたことの文を返す。空の作業名にしたときは、消したことを伝える。
func WorkNameChanged(workName, seat string) string {
	return WorkNameChangedIn(&i18nmsg.Messages{}, workName, seat)
}

// WorkNameChangedIn は、WorkNameChanged を m の言語で返す。
func WorkNameChangedIn(m *i18nmsg.Messages, workName, seat string) string {
	if strings.TrimSpace(workName) == "" {
		return m.CommandChangeResetWork(seat)
	}
	return m.CommandChangeUpdateWork(workName, seat)
}
