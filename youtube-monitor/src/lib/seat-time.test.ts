import { getElapsedRatio } from './seat-time'

const minute = 60_000

test.each([
	['halfway', 0, 10 * minute, 5 * minute, 0.5],
	[
		'not full while less than a minute remains',
		0,
		5 * minute,
		4.5 * minute,
		0.9,
	],
	['after the planned time', 0, 5 * minute, 6 * minute, 1],
	['before entering because of clock differences', minute, 5 * minute, 0, 0],
	['planned to leave before entering', 2 * minute, minute, 0, 0],
	['entered and leaving at the same time', minute, minute, minute, 1],
])('%s', (_, enteredAt, until, now, ratio) => {
	expect(getElapsedRatio(enteredAt, until, now)).toBeCloseTo(ratio)
})
