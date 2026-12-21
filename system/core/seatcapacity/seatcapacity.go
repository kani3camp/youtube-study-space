// Package seatcapacity は、部屋の定員と席の利用状況から希望席数を計算する。
//
// 計算の規則は YouTube モニター（youtube-monitor/src/rooms/max-seats.ts と
// youtube-monitor/src/components/main-content-derived.ts の deriveRoomState）と同じでなければならない。
// testdata/desired-seats-golden.json を両方のテストで読み、同じ入力から同じ結果になることを確かめる。
package seatcapacity

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
)

// roomCapacitiesJSON は、モニターの部屋定義から生成した定員の一覧。手で編集しない。
// 部屋の定義を変えたら、youtube-monitor/ で `pnpm generate:room-capacities` を実行して更新する。
//
//go:embed room-capacities.json
var roomCapacitiesJSON []byte

// MaxSeats は、一般席・メンバー席それぞれに受け付ける席数の上限。誤った席数の要求で、空席を探す処理などの負荷が際限なく増えるのを防ぐ。
// 通常の運用で必要になる席数より十分に大きくし、部屋を増やしても届かないことをテストで確かめる。
const MaxSeats = 1000

// SeatTypeCapacity は、一般席またはメンバー席の定員。
type SeatTypeCapacity struct {
	// BasicSeats は、常に表示する基本の部屋の席数の合計。
	BasicSeats int `json:"basicSeats"`
	// TemporaryRoomSeats は、臨時の部屋の席数を、追加する順に並べたもの。最後まで使うと先頭に戻る。
	TemporaryRoomSeats []int `json:"temporaryRoomSeats"`
}

// RoomConfig は、1つの部屋構成（モニターの NEXT_PUBLIC_ROOM_CONFIG に対応する）の定員。
type RoomConfig struct {
	General SeatTypeCapacity `json:"general"`
	Member  SeatTypeCapacity `json:"member"`
}

// LoadRoomConfig は、名前（PROD または DEV）で部屋構成の定員を返す。
func LoadRoomConfig(name string) (RoomConfig, error) {
	var configs map[string]RoomConfig
	if err := json.Unmarshal(roomCapacitiesJSON, &configs); err != nil {
		return RoomConfig{}, fmt.Errorf("parse room capacities: %w", err)
	}
	config, ok := configs[name]
	if !ok {
		return RoomConfig{}, errors.New("unknown room config")
	}
	return config, nil
}

// Demand は、希望席数を決める設定と利用状況。
type Demand struct {
	FixedMaxSeatsEnabled     bool
	YoutubeMembershipEnabled bool
	// MinVacancyRate は倍精度で渡す。単精度に丸めると、切り上げの境目でモニターと1席分の差が出て、
	// 臨時の部屋1つ分だけ結果が変わることがある。
	MinVacancyRate  float64
	NumGeneralSeats int // 使用中の一般席の数
	NumMemberSeats  int // 使用中のメンバー席の数
}

// Seats は、一般席とメンバー席の席数の組。
type Seats struct {
	General int
	Member  int
}

// DesiredSeats は、設定と利用状況から希望席数を計算する。
func (c RoomConfig) DesiredSeats(demand Demand) Seats {
	desired := Seats{General: c.General.desired(demand.FixedMaxSeatsEnabled, demand.NumGeneralSeats, demand.MinVacancyRate)}
	if demand.YoutubeMembershipEnabled {
		desired.Member = c.Member.desired(demand.FixedMaxSeatsEnabled, demand.NumMemberSeats, demand.MinVacancyRate)
	}
	return desired
}

// CanProduce は、利用状況やモードが何であれ、この部屋構成から計算し得る席数の組かどうかを返す。
// false なら、利用状況の読み取りのずれではなく、相手が違う部屋の定義で計算している。
func (c RoomConfig) CanProduce(seats Seats) bool {
	return c.General.canProduce(seats.General) && (seats.Member == 0 || c.Member.canProduce(seats.Member))
}

func (c SeatTypeCapacity) desired(fixed bool, numUsedSeats int, minVacancyRate float64) int {
	if fixed || math.IsNaN(minVacancyRate) || math.IsInf(minVacancyRate, 0) || minVacancyRate >= 1 {
		return c.BasicSeats
	}
	minSeats := int(math.Ceil(float64(numUsedSeats) / (1 - math.Max(minVacancyRate, 0))))
	return c.expand(minSeats)
}

// expand は、基本の部屋に臨時の部屋を順に足し、minSeats 以上になった時点の席数を返す。
func (c SeatTypeCapacity) expand(minSeats int) int {
	total := c.temporarySeatsTotal()
	if minSeats <= c.BasicSeats || total == 0 {
		return c.BasicSeats
	}
	// 臨時の部屋を一巡する分はまとめて足し、空席率が1に近くても繰り返しの回数を部屋の数に抑える。
	seats := c.BasicSeats + (minSeats-c.BasicSeats)/total*total
	for _, roomSeats := range c.TemporaryRoomSeats {
		if seats >= minSeats {
			break
		}
		seats += roomSeats
	}
	return seats
}

func (c SeatTypeCapacity) canProduce(seats int) bool {
	return seats >= c.BasicSeats && c.expand(seats) == seats
}

func (c SeatTypeCapacity) temporarySeatsTotal() int {
	total := 0
	for _, roomSeats := range c.TemporaryRoomSeats {
		total += roomSeats
	}
	return total
}
