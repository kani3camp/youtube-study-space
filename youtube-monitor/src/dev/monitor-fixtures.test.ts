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
})
