package workspaceapp

import "app.modules/core/repository"

// 席がすいている間のおまかせ入室で、すでに座っている人の近くの席を先に試すための定数。
//
// 部屋の境目は Bot 側では分からない（席番号は部屋をまたいで通し番号）ため、
// 「近い」は席番号の差だけで決める。同じ部屋とは限らない。
const (
	// nearSeatMaxFillPercent 以下しか席が埋まっていないときだけ、近くの席を優先する。
	// これを超えたときは従来どおり空席からランダムに選ぶ。
	nearSeatMaxFillPercent = 30
	// nearSeatMinGap〜nearSeatMaxGap 離れた席を「近く」とみなす。
	// すぐ隣（差1）は近すぎるため優先しない。
	nearSeatMinGap = 2
	nearSeatMaxGap = 4
)

// prioritizeNearSeatCandidates は、シャッフル済みの空席候補を試す順に並べ替える。
//
// 席の埋まり具合（max_seats に対する割合）が nearSeatMaxFillPercent 以下で、1人以上座っているときだけ、
// 「だれかの席から番号が nearSeatMinGap〜nearSeatMaxGap 離れ、かつ誰の隣（差1）でもない空席」を
// 元の（ランダムな）順序のまま先頭へ寄せる。残りの空席はその後ろに元の順序のまま続く。
// それ以外のときは入力をそのまま返すので、結果は従来のランダム選択と同じになる。
//
// max_seats を超える番号の席（席数が減った直後に残っている人）は、埋まり具合には数えないが、
// 近さの判定にはほかの席と同じように使う。
//
// 変えるのは試す順番だけで、空席かどうか・入室制限にかからないかの確認は呼び出し側が行う。
// seats は呼び出し側がすでに読み込んでいる席の一覧で、ここでは読み取りを増やさない。
func prioritizeNearSeatCandidates(shuffledVacantSeatIDs []int, seats []repository.SeatDoc, maxSeats int) []int {
	used := make(map[int]struct{}, len(seats))
	occupiedWithinMax := 0
	for _, seat := range seats {
		used[seat.SeatID] = struct{}{}
		if 1 <= seat.SeatID && seat.SeatID <= maxSeats {
			occupiedWithinMax++
		}
	}
	if occupiedWithinMax == 0 || occupiedWithinMax*100 > maxSeats*nearSeatMaxFillPercent {
		return shuffledVacantSeatIDs
	}

	isUsed := func(id int) bool {
		_, ok := used[id]
		return ok
	}
	isNear := func(id int) bool {
		if isUsed(id-1) || isUsed(id+1) {
			return false
		}
		for gap := nearSeatMinGap; gap <= nearSeatMaxGap; gap++ {
			if isUsed(id-gap) || isUsed(id+gap) {
				return true
			}
		}
		return false
	}

	ordered := make([]int, 0, len(shuffledVacantSeatIDs))
	var rest []int
	for _, id := range shuffledVacantSeatIDs {
		if isNear(id) {
			ordered = append(ordered, id)
		} else {
			rest = append(rest, id)
		}
	}
	return append(ordered, rest...)
}
