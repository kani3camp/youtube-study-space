package seatcapacity

import (
	"encoding/json"
	"math"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type goldenCase struct {
	Name                     string     `json:"name"`
	Rooms                    RoomConfig `json:"rooms"`
	FixedMaxSeatsEnabled     bool       `json:"fixedMaxSeatsEnabled"`
	YoutubeMembershipEnabled bool       `json:"youtubeMembershipEnabled"`
	MinVacancyRate           float64    `json:"minVacancyRate"`
	NumGeneralSeats          int        `json:"numGeneralSeats"`
	NumMemberSeats           int        `json:"numMemberSeats"`
	Want                     struct {
		General int `json:"general"`
		Member  int `json:"member"`
	} `json:"want"`
}

// 同じファイルを youtube-monitor/src/rooms/desired-seats-golden.test.ts でも読む。
func TestDesiredSeats_MatchesSharedGolden(t *testing.T) {
	raw, err := os.ReadFile("testdata/desired-seats-golden.json")
	require.NoError(t, err)
	var cases []goldenCase
	require.NoError(t, json.Unmarshal(raw, &cases))
	require.NotEmpty(t, cases)

	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			got := tc.Rooms.DesiredSeats(Demand{
				FixedMaxSeatsEnabled:     tc.FixedMaxSeatsEnabled,
				YoutubeMembershipEnabled: tc.YoutubeMembershipEnabled,
				MinVacancyRate:           tc.MinVacancyRate,
				NumGeneralSeats:          tc.NumGeneralSeats,
				NumMemberSeats:           tc.NumMemberSeats,
			})

			assert.Equal(t, Seats{General: tc.Want.General, Member: tc.Want.Member}, got)
			assert.True(t, tc.Rooms.CanProduce(got), "計算した席数は、その部屋構成から計算し得る値である")
		})
	}
}

// JSON で表せない値は golden に入れられないため、ここで確かめる。
func TestDesiredSeats_NonFiniteVacancyRateKeepsBasicSeats(t *testing.T) {
	rooms := RoomConfig{General: SeatTypeCapacity{BasicSeats: 10, TemporaryRoomSeats: []int{5}}}
	for _, rate := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		assert.Equal(t, 10, rooms.DesiredSeats(Demand{MinVacancyRate: rate, NumGeneralSeats: 20}).General)
	}
}

func TestLoadRoomConfig(t *testing.T) {
	for _, name := range []string{"PROD", "DEV"} {
		config, err := LoadRoomConfig(name)
		require.NoError(t, err)
		for _, capacity := range []SeatTypeCapacity{config.General, config.Member} {
			assert.Positive(t, capacity.BasicSeats)
			assert.Positive(t, capacity.temporarySeatsTotal())
		}
	}

	_, err := LoadRoomConfig("")
	require.Error(t, err)
}

func TestCanProduce(t *testing.T) {
	rooms := RoomConfig{
		General: SeatTypeCapacity{BasicSeats: 10, TemporaryRoomSeats: []int{3, 4}},
		Member:  SeatTypeCapacity{BasicSeats: 6, TemporaryRoomSeats: []int{2}},
	}
	for _, seats := range []Seats{{10, 0}, {13, 6}, {17, 8}, {20, 10}, {24, 12}} {
		assert.True(t, rooms.CanProduce(seats), "%+v", seats)
	}
	for _, seats := range []Seats{{9, 6}, {12, 6}, {18, 6}, {10, 5}, {10, 7}} {
		assert.False(t, rooms.CanProduce(seats), "%+v", seats)
	}
}

// Bot に別の環境の部屋構成を指定した取り違えは、モニターが送った席数がその構成から作れないことで見つける。
// そのため、どちらの環境の基本の席数も、もう一方の部屋構成から作れない値に保つ。
func TestBasicSeatsCannotBeProducedByTheOtherRoomConfig(t *testing.T) {
	for name, other := range map[string]string{"PROD": "DEV", "DEV": "PROD"} {
		t.Run(name, func(t *testing.T) {
			rooms, err := LoadRoomConfig(name)
			require.NoError(t, err)
			otherRooms, err := LoadRoomConfig(other)
			require.NoError(t, err)

			assert.False(t, otherRooms.CanProduce(Seats{General: rooms.General.BasicSeats, Member: rooms.Member.BasicSeats}))
		})
	}
}

// 席数の上限は、通常の運用で計算される希望席数では届かない大きさに保つ。
// 基本の部屋と臨時の部屋を全部使う席数の2倍の人が座っても、空席率 0.3 で上限を超えない。
func TestMaxSeatsHasHeadroomForEveryRoomConfig(t *testing.T) {
	for _, name := range []string{"PROD", "DEV"} {
		t.Run(name, func(t *testing.T) {
			rooms, err := LoadRoomConfig(name)
			require.NoError(t, err)
			desired := rooms.DesiredSeats(Demand{
				YoutubeMembershipEnabled: true,
				MinVacancyRate:           0.3,
				NumGeneralSeats:          2 * (rooms.General.BasicSeats + rooms.General.temporarySeatsTotal()),
				NumMemberSeats:           2 * (rooms.Member.BasicSeats + rooms.Member.temporarySeatsTotal()),
			})
			assert.LessOrEqual(t, desired.General, MaxSeats)
			assert.LessOrEqual(t, desired.Member, MaxSeats)
		})
	}
}
