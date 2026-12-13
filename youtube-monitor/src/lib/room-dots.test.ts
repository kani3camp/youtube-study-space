import {
	layoutRoomDots,
	ROOM_DOTS_GROUP_GAP_PX,
	ROOM_DOTS_MAX_WIDTH_PX,
} from './room-dots'

const rooms = (general: number, member: number) => [
	...Array<boolean>(general).fill(false),
	...Array<boolean>(member).fill(true),
]

const totalWidth = (dots: ReturnType<typeof layoutRoomDots>) =>
	dots.reduce((width, dot) => width + dot.widthPx + dot.gapPx, 0)

test.each([
	[1, 0],
	[7, 6],
	[16, 12],
	[30, 20],
])('%i general and %i member rooms fit in the width', (general, member) => {
	const pages = rooms(general, member)
	for (const current of [0, general - 1, pages.length - 1]) {
		const dots = layoutRoomDots(pages, current)
		expect(dots).toHaveLength(pages.length)
		expect(totalWidth(dots)).toBeLessThanOrEqual(ROOM_DOTS_MAX_WIDTH_PX + 0.001)
		expect(dots.filter(({ isCurrent }) => isCurrent)).toHaveLength(1)
		expect(dots[current].widthPx).toBeGreaterThan(dots[current].heightPx)
	}
})

test('only the gap before the first member room is wider', () => {
	const dots = layoutRoomDots(rooms(7, 6), 2)
	const regularGap = dots[1].gapPx
	expect(dots[0].gapPx).toBe(0)
	expect(dots[7].gapPx).toBeCloseTo(regularGap + ROOM_DOTS_GROUP_GAP_PX)
	expect(dots.filter(({ gapPx }) => gapPx > regularGap + 0.001)).toHaveLength(1)
})
