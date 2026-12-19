package workspaceapp

import (
	"context"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
)

func seatDocsOf(ids ...int) []repository.SeatDoc {
	seats := make([]repository.SeatDoc, 0, len(ids))
	for _, id := range ids {
		seats = append(seats, repository.SeatDoc{SeatID: id, UserID: "other-user"})
	}
	return seats
}

// 1..maxSeats のうち used 以外を、乱数を固定してシャッフルした空席候補を返す。
func shuffledVacant(maxSeats int, used []int, seed int64) []int {
	var vacant []int
	for id := 1; id <= maxSeats; id++ {
		if !slices.Contains(used, id) {
			vacant = append(vacant, id)
		}
	}
	r := rand.New(rand.NewSource(seed))
	r.Shuffle(len(vacant), func(i, j int) { vacant[i], vacant[j] = vacant[j], vacant[i] })
	return vacant
}

func TestPrioritizeNearSeatCandidates(t *testing.T) {
	t.Run("すいているとき、だれかの席から2〜4離れた空席が先に並び、すぐ隣は優先されない", func(t *testing.T) {
		const maxSeats = 30
		used := []int{10}
		// 10 の近く: 6,7,8（下）と 12,13,14（上）。9 と 11 はすぐ隣、5 と 15 は遠い。
		wantNear := []int{6, 7, 8, 12, 13, 14}
		for seed := int64(1); seed <= 20; seed++ {
			input := shuffledVacant(maxSeats, used, seed)
			got := prioritizeNearSeatCandidates(slices.Clone(input), seatDocsOf(used...), maxSeats)

			assert.ElementsMatch(t, input, got, "席の集合は変えず、順番だけ変える (seed=%d)", seed)
			assert.ElementsMatch(t, wantNear, got[:len(wantNear)], "近くの席が先頭に来る (seed=%d)", seed)
			assert.NotContains(t, got[:len(wantNear)], 9)
			assert.NotContains(t, got[:len(wantNear)], 11)
		}
	})

	t.Run("近くの席どうし、近くでない席どうしの順序は元のランダムな順序のまま", func(t *testing.T) {
		const maxSeats = 30
		used := []int{10}
		input := shuffledVacant(maxSeats, used, 7)
		got := prioritizeNearSeatCandidates(slices.Clone(input), seatDocsOf(used...), maxSeats)

		isNear := func(id int) bool { return slices.Contains([]int{6, 7, 8, 12, 13, 14}, id) }
		var wantNear, wantRest []int
		for _, id := range input {
			if isNear(id) {
				wantNear = append(wantNear, id)
			} else {
				wantRest = append(wantRest, id)
			}
		}
		assert.Equal(t, append(wantNear, wantRest...), got)
	})

	t.Run("別の人の隣になる席は、ほかの人から2〜4離れていても優先されない", func(t *testing.T) {
		const maxSeats = 40
		used := []int{10, 13}
		input := shuffledVacant(maxSeats, used, 3)
		got := prioritizeNearSeatCandidates(slices.Clone(input), seatDocsOf(used...), maxSeats)

		// 12 は 10 から2離れるが 13 の隣。11・14・9 も誰かの隣。
		wantNear := []int{6, 7, 8, 15, 16, 17}
		assert.ElementsMatch(t, wantNear, got[:len(wantNear)])
		for _, adjacent := range []int{9, 11, 12, 14} {
			assert.GreaterOrEqual(t, slices.Index(got, adjacent), len(wantNear), "席%dは近くの席として先頭に出ない", adjacent)
		}
	})

	t.Run("埋まり具合がちょうど3割までは近くを優先し、1席増えて3割を超えたら従来と同じ順序のまま", func(t *testing.T) {
		const maxSeats = 10
		atBoundary := []int{1, 5, 10} // 3/10 = 30%
		input := shuffledVacant(maxSeats, atBoundary, 5)
		got := prioritizeNearSeatCandidates(slices.Clone(input), seatDocsOf(atBoundary...), maxSeats)
		// 2・4・6・9 は誰かの隣なので外れ、3（1と5から）・7（5と10から）・8（5と10から）が近くの席になる。
		assert.ElementsMatch(t, []int{3, 7, 8}, got[:3])

		overBoundary := []int{1, 5, 10, 7} // 4/10 = 40%
		input = shuffledVacant(maxSeats, overBoundary, 5)
		assert.Equal(t, input, prioritizeNearSeatCandidates(slices.Clone(input), seatDocsOf(overBoundary...), maxSeats))
	})

	t.Run("3割ちょうどの判定は端数で切り上げず、137席では41席までが対象", func(t *testing.T) {
		const maxSeats = 137
		atBoundary := make([]int, 0, 42)
		for id := 1; id <= 118; id += 3 {
			atBoundary = append(atBoundary, id)
		}
		atBoundary = append(atBoundary, 125)
		input := shuffledVacant(maxSeats, atBoundary, 9)
		got := prioritizeNearSeatCandidates(slices.Clone(input), seatDocsOf(atBoundary...), maxSeats)

		// 118以下の空席はすべて誰かの隣。118と125の間では119・124が隣で、130以降は遠い。
		wantNear := []int{120, 121, 122, 123, 127, 128, 129}
		var wantRest []int
		for _, id := range input {
			if !slices.Contains(wantNear, id) {
				wantRest = append(wantRest, id)
			}
		}
		require.Len(t, got, len(input))
		assert.ElementsMatch(t, wantNear, got[:len(wantNear)])
		assert.ElementsMatch(t, wantRest, got[len(wantNear):])

		overBoundary := append(atBoundary, 137)
		input = shuffledVacant(maxSeats, overBoundary, 9)
		assert.Equal(t, input, prioritizeNearSeatCandidates(slices.Clone(input), seatDocsOf(overBoundary...), maxSeats))
	})

	t.Run("混んでいるときは従来と同じ順序のまま", func(t *testing.T) {
		const maxSeats = 20
		used := []int{1, 3, 5, 7, 9, 11, 13, 15}
		input := shuffledVacant(maxSeats, used, 2)
		assert.Equal(t, input, prioritizeNearSeatCandidates(slices.Clone(input), seatDocsOf(used...), maxSeats))
	})

	t.Run("0人のときは従来と同じ順序のまま", func(t *testing.T) {
		const maxSeats = 20
		input := shuffledVacant(maxSeats, nil, 2)
		assert.Equal(t, input, prioritizeNearSeatCandidates(slices.Clone(input), nil, maxSeats))
	})

	t.Run("近くに空席がないときは従来と同じ順序のまま", func(t *testing.T) {
		const maxSeats = 30
		used := []int{10}
		// 近くの席（6,7,8,12,13,14）を含まない空席だけが残っている状況。
		input := []int{25, 1, 20, 9, 11, 30}
		assert.Equal(t, input, prioritizeNearSeatCandidates(slices.Clone(input), seatDocsOf(used...), maxSeats))
	})

	t.Run("max_seats を超える番号の席は埋まり具合に数えない", func(t *testing.T) {
		const maxSeats = 10
		// 範囲内は2席（20%）。範囲外の席（縮小直後に残っている席など）を数えると3割を超えてしまう。
		used := []int{2, 9, 11, 12, 13}
		input := shuffledVacant(maxSeats, used, 4)
		got := prioritizeNearSeatCandidates(slices.Clone(input), seatDocsOf(used...), maxSeats)
		assert.NotEqual(t, input, got)
		assert.ElementsMatch(t, input, got)
	})
}

func newNearSeatTestApp(t *testing.T, constants repository.ConstantsConfigDoc, usedSeatIDs []int, limitedSeatIDs []int, fixedNow time.Time) *WorkspaceApp {
	t.Helper()
	const userID = "near-seat-user"
	ctrl := gomock.NewController(t)
	mockDB := mock_repository.NewMockRepository(ctrl)
	// 席の一覧の読み取りは1回だけ（近くの席を調べるために読み取りを増やさない）。
	mockDB.EXPECT().ReadGeneralSeats(gomock.Any()).Return(seatDocsOf(usedSeatIDs...), nil).Times(1)
	mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), gomock.Any()).Return(constants, nil).Times(1)
	mockDB.EXPECT().ReadSeatLimitsWHITEListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), userID, false).Return(nil, nil).AnyTimes()
	mockDB.EXPECT().ReadSeatLimitsBLACKListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), userID, false).
		DoAndReturn(func(_ context.Context, seatID int, _ string, _ bool) ([]repository.SeatLimitDoc, error) {
			if slices.Contains(limitedSeatIDs, seatID) {
				return []repository.SeatLimitDoc{{SeatID: seatID, UserID: userID, Until: fixedNow.Add(time.Hour)}}, nil
			}
			return nil, nil
		}).AnyTimes()
	mockDB.EXPECT().GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), userID, gomock.Any(), false).Return(nil, nil).AnyTimes()
	mockDB.EXPECT().GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), userID, gomock.Any(), false).Return(nil, nil).AnyTimes()
	return &WorkspaceApp{
		Configs:    &Configs{Constants: constants},
		Repository: mockDB,
		nowFunc:    func() time.Time { return fixedNow },
	}
}

// おまかせ入室全体の経路で、近くの席の優先と入室制限の確認が両立する。
func TestRandomAvailableSeatIDForUser_PrefersNearSeatsWhenRoomIsQuiet(t *testing.T) {
	const userID = "near-seat-user"
	constants := repository.ConstantsConfigDoc{MaxSeats: 30}
	nearSeatIDs := []int{6, 7, 8, 12, 13, 14}
	baseTime := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())

	t.Run("すいている時は、近くの席のどれかを選ぶ", func(t *testing.T) {
		picked := map[int]bool{}
		for i := 0; i < 60; i++ {
			fixedNow := baseTime.Add(time.Duration(i) * time.Nanosecond)
			app := newNearSeatTestApp(t, constants, []int{10}, nil, fixedNow)
			seatID, err := app.RandomAvailableSeatIDForUser(context.Background(), nil, userID, false)
			require.NoError(t, err)
			require.Contains(t, nearSeatIDs, seatID)
			picked[seatID] = true
		}
		assert.Greater(t, len(picked), 1, "近くの候補の中ではランダムに選ばれる")
	})

	t.Run("近くの席のうち入室制限中の席は飛ばし、残りの近くの席を選ぶ", func(t *testing.T) {
		for i := 0; i < 30; i++ {
			fixedNow := baseTime.Add(time.Duration(i) * time.Nanosecond)
			app := newNearSeatTestApp(t, constants, []int{10}, []int{6, 7, 8, 12, 13}, fixedNow)
			seatID, err := app.RandomAvailableSeatIDForUser(context.Background(), nil, userID, false)
			require.NoError(t, err)
			assert.Equal(t, 14, seatID)
		}
	})

	t.Run("近くの席がすべて入室制限中なら、ほかの空席を選ぶ", func(t *testing.T) {
		for i := 0; i < 30; i++ {
			fixedNow := baseTime.Add(time.Duration(i) * time.Nanosecond)
			app := newNearSeatTestApp(t, constants, []int{10}, nearSeatIDs, fixedNow)
			seatID, err := app.RandomAvailableSeatIDForUser(context.Background(), nil, userID, false)
			require.NoError(t, err)
			assert.NotContains(t, nearSeatIDs, seatID)
			assert.NotEqual(t, 10, seatID, "使用中の席は選ばない")
		}
	})

	t.Run("0人のときは従来と同じ席（シャッフル後の先頭）を選ぶ", func(t *testing.T) {
		app := newNearSeatTestApp(t, constants, nil, nil, baseTime)
		seatID, err := app.RandomAvailableSeatIDForUser(context.Background(), nil, userID, false)
		require.NoError(t, err)
		assert.Equal(t, shuffledVacantAt(constants.MaxSeats, nil, baseTime)[0], seatID)
	})

	t.Run("混んでいる時は従来と同じ席（シャッフル後の先頭）を選ぶ", func(t *testing.T) {
		used := []int{1, 3, 5, 7, 9, 11, 13, 15, 17, 19}
		app := newNearSeatTestApp(t, constants, used, nil, baseTime)
		seatID, err := app.RandomAvailableSeatIDForUser(context.Background(), nil, userID, false)
		require.NoError(t, err)
		assert.Equal(t, shuffledVacantAt(constants.MaxSeats, used, baseTime)[0], seatID)
	})
}

// 従来の実装（空席番号を昇順に並べ、currentTime の UnixNano で乱数を固定してシャッフル）と同じ並びを作る。
func shuffledVacantAt(maxSeats int, used []int, now time.Time) []int {
	var vacant []int
	for id := 1; id <= maxSeats; id++ {
		if !slices.Contains(used, id) {
			vacant = append(vacant, id)
		}
	}
	r := rand.New(rand.NewSource(now.UnixNano()))
	r.Shuffle(len(vacant), func(i, j int) { vacant[i], vacant[j] = vacant[j], vacant[i] })
	return vacant
}
