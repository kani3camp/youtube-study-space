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

// InCommandFor は、席を指定せずに、isMemberSeat が表す種類の席（一般席かメンバー限定席）へ入室するコマンド名を返す。
// メンバー限定席用のコマンドはメンバーしか使えないため、isMemberSeat が true になるのは、メンバーへの案内だけにする。
func InCommandFor(isMemberSeat bool) string {
	if isMemberSeat {
		return utils.MemberInCommand
	}
	return utils.InCommand
}

// inZeroCommandFor は、座っている人が、isMemberSeat が表す種類の席のうち空いている一番小さい番号へ移るコマンド名を返す。
// 席を指定しない !in・/in は、同じ種類の席に座っている人の席を変えないため、席の移動の案内には使わない。
func inZeroCommandFor(isMemberSeat bool) string {
	if isMemberSeat {
		return utils.MemberInZeroCommand
	}
	return utils.InZeroCommand
}
