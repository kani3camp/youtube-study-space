package presenter

import (
	"strconv"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/utils"
)

// Text は、返事の部品。m の言語の文を返す。m のゼロ値を渡すと、日本語の返事に使う文を返す。
// 呼ばれるのは席や利用者の値が変わった後のこともあるため、差し込む値は作る時点で変数へ取っておく。
type Text func(m *i18nmsg.Messages) string

func SeatIDStr(seatID int, isMemberSeat bool) string {
	return SeatIDStrIn(&i18nmsg.Messages{}, seatID, isMemberSeat)
}

// SeatIDStrIn は、SeatIDStr を m の言語で返す。
func SeatIDStrIn(m *i18nmsg.Messages, seatID int, isMemberSeat bool) string {
	if isMemberSeat {
		return m.CommonVipSeatId(seatID)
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
