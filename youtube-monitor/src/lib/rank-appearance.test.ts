import { getContrastRatio, rgba } from './color-contrast'
import { getRankColor, rankBadgeBackground } from './rank-appearance'

const fromHex = (hex: string) =>
	rgba(
		Number.parseInt(hex.slice(1, 3), 16),
		Number.parseInt(hex.slice(3, 5), 16),
		Number.parseInt(hex.slice(5, 7), 16),
	)

test.each([1, 2, 3, 4, 5, 6, 7, 8, 9, 10])(
	'R%i is at least 4.5:1 on the badge',
	(rank) => {
		const color = getRankColor(rank)
		expect(color).toBeDefined()
		expect(
			getContrastRatio(fromHex(color as string), fromHex(rankBadgeBackground)),
		).toBeGreaterThanOrEqual(4.5)
	},
)

test('an unknown rank has no color', () => {
	expect(getRankColor(0)).toBeUndefined()
	expect(getRankColor(11)).toBeUndefined()
})
