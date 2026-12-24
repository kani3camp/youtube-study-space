package presenter

import (
	"strconv"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/utils"
)

func SeatIDStr(seatID int, isMemberSeat bool) string {
	if isMemberSeat {
		return i18nmsg.CommonVipSeatId(seatID)
	}
	return strconv.Itoa(seatID)
}

// InCommandFor は、席を指定せずに同じ種類の席（一般席かメンバー限定席）へ入室するコマンド名を返す。
// 一般席用のコマンドは一般席に入室させるため、メンバー限定席の利用者への案内には使わない。
func InCommandFor(isMemberSeat bool) string {
	if isMemberSeat {
		return utils.MemberInCommand
	}
	return utils.InCommand
}
