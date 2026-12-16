import {
	CROWDED_NUM_PEOPLE,
	createCrowdedPages,
	createRoomPages,
} from './monitor-fixtures'

describe('monitor fixtures', () => {
	test('the crowded sample opens every production room and fills the displayed one', () => {
		const { pages, currentPageIndex, seats } = createCrowdedPages(21)
		expect(pages).toHaveLength(28)
		expect(pages.filter((page) => !page.memberOnly)).toHaveLength(16)
		expect(pages[currentPageIndex].memberOnly).toBe(true)
		expect(pages[currentPageIndex].usedSeats).toHaveLength(
			pages[currentPageIndex].roomLayout.seats.length,
		)
		expect(seats).toHaveLength(CROWDED_NUM_PEOPLE)
	})

	test('the regular sample shows exactly one room with unique page keys', () => {
		const { pages, currentPageIndex } = createRoomPages('cafeRainy')
		expect(pages.filter((page) => page.display)).toEqual([
			pages[currentPageIndex],
		])
		expect(
			new Set(pages.map((page) => `${page.memberOnly}-${page.firstSeatId}`))
				.size,
		).toBe(pages.length)
	})

	test('the guide samples keep the production seat numbers and fictional names', () => {
		const general = createRoomPages('guideGeneral')
		const shown = general.pages[general.currentPageIndex]
		expect(shown.firstSeatId).toBeGreaterThan(1)
		expect(shown.usedSeats.map((seat) => seat.seat_id)).toEqual(
			[1, 2, 4, 5, 7, 9, 11].map((id) => shown.firstSeatId + id - 1),
		)
		// 画面の人数は、表示していない部屋の人も含めた全部屋の合計になる。
		expect(general.seats).toHaveLength(12)
		expect(new Set(general.seats.map((seat) => seat.seat_id)).size).toBe(12)
		const member = createRoomPages('guideMember')
		expect(member.pages[member.currentPageIndex].memberOnly).toBe(true)
		expect(member.pages[member.currentPageIndex].firstSeatId).toBe(1)
		for (const { user_display_name } of [...general.seats, ...member.seats]) {
			expect(user_display_name).toMatch(/^Sample [A-Z]$/)
		}
	})
})
