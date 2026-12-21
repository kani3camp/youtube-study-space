import { steppedEasing } from './stepped-easing'

const parse = (easing: string) =>
	easing
		.replace(/^linear\((.*)\)$/, '$1')
		.split(', ')
		.map((stop) => stop.split(' ').map(Number.parseFloat))

describe('steppedEasing', () => {
	test('holds each value for an equal share of the time and ends at 1', () => {
		expect(steppedEasing([0, 0, 1, 1], 4)).toBe(
			'linear(0.2500 0.00% 25.00%, 0.5000 25.00% 50.00%, 0.7500 50.00% 75.00%, 1.0000 75.00% 100.00%)',
		)
	})

	test('follows the curve', () => {
		// cubic-bezier(0.42, 0, 0.58, 1) は、半分の時間でちょうど半分、前半は直線より遅い。
		const values = parse(steppedEasing([0.42, 0, 0.58, 1], 20)).map(
			([value]) => value,
		)
		expect(values[9]).toBeCloseTo(0.5, 3)
		expect(values[4]).toBeLessThan(0.15)
		expect(values).toEqual([...values].sort((a, b) => a - b))
	})
})
