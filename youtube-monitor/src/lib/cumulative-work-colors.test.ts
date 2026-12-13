import { getContrastRatio, rgba } from './color-contrast'
import { cumulativeWorkColors, seatNumberInk } from './cumulative-work-colors'

const fromHex = (hex: string) =>
	rgba(
		Number.parseInt(hex.slice(1, 3), 16),
		Number.parseInt(hex.slice(3, 5), 16),
		Number.parseInt(hex.slice(5, 7), 16),
	)

test.each(cumulativeWorkColors)(
	'the seat number is at least 4.5:1 on $hex',
	({ hex }) => {
		expect(
			getContrastRatio(fromHex(seatNumberInk), fromHex(hex)),
		).toBeGreaterThanOrEqual(4.5)
	},
)
