import type { RoomScene } from '../types/room-layout'
import {
	getDaylightView,
	getSubstituteImages,
	getUpcomingDaylightView,
	toMinuteOfDay,
} from './daylight'

const daylight: RoomScene = {
	frames: [
		{ at: '04:40', image: 'night' },
		{ at: '05:45', image: '0545' },
		{ at: '06:50', image: '0650' },
		{ at: '10:30', image: 'day' },
		{ at: '15:00', image: '1500' },
		{ at: '17:15', image: '1715' },
		{ at: '18:15', image: '1815' },
		{ at: '19:30', image: 'night' },
	],
	lamps: { on: ['17:00', '18:30'], off: ['05:00', '06:30'] },
	seat_lights: [],
	seats: [],
}

const viewAt = (time: `${number}:${number}`, source = daylight) =>
	getDaylightView(source, toMinuteOfDay(time))

describe('daylight of a room', () => {
	test.each([
		['00:00', 'night', 'night', 0],
		['04:39', 'night', 'night', 0],
		['04:40', 'night', '0545', 0],
		['05:00', 'night', '0545', 20 / 65],
		['05:45', '0545', '0650', 0],
		['06:30', '0545', '0650', 45 / 65],
		['10:29', '0650', 'day', 219 / 220],
		['10:30', 'day', '1500', 0],
		['17:00', '1500', '1715', 120 / 135],
		['18:30', '1815', 'night', 15 / 75],
		['19:29', '1815', 'night', 74 / 75],
		['19:30', 'night', 'night', 0],
		['23:59', 'night', 'night', 0],
	] as const)('at %s mixes %s and %s', (time, from, to, ratio) => {
		const view = viewAt(time)
		expect([view.from, view.to]).toEqual([from, to])
		expect(view.ratio).toBeCloseTo(ratio)
	})

	test.each([
		['00:00', 1],
		['05:00', 1],
		['05:45', 0.5],
		['06:29', 0],
		['06:30', 0],
		['12:00', 0],
		['17:00', 0],
		['17:45', 0.5],
		['18:30', 1],
		['23:59', 1],
	] as const)('at %s the seat lights are at %d', (time, level) => {
		expect(viewAt(time).lampLevel).toBeCloseTo(level, 2)
	})

	test('never jumps from one minute to the next, also across midnight', () => {
		/** その時刻に、それぞれの絵が見えている割合 */
		const weightsAt = (minute: number) => {
			const { from, to, ratio, lampLevel } = getDaylightView(daylight, minute)
			const weights = new Map([[from, 1 - ratio]])
			weights.set(to, (weights.get(to) ?? 0) + ratio)
			return { weights, lampLevel }
		}
		for (let minute = 0; minute < 24 * 60; minute++) {
			const before = weightsAt(minute)
			const after = weightsAt((minute + 1) % (24 * 60))
			for (const { image } of daylight.frames) {
				expect(
					Math.abs(
						(after.weights.get(image) ?? 0) - (before.weights.get(image) ?? 0),
					),
					`${image} at ${minute}`,
				).toBeLessThan(0.02)
			}
			expect(Math.abs(after.lampLevel - before.lampLevel)).toBeLessThan(0.02)
		}
	})

	test('mixes across midnight when the last image differs from the first', () => {
		const view = viewAt('00:00', {
			...daylight,
			frames: [
				{ at: '04:00', image: 'a' },
				{ at: '20:00', image: 'b' },
			],
		})
		expect(view).toMatchObject({ from: 'b', to: 'a', ratio: 0.5 })
	})

	test('knows the next image and the seat lights shortly before they are used', () => {
		const upcomingAt = (time: `${number}:${number}`) =>
			getUpcomingDaylightView(daylight, toMinuteOfDay(time))
		expect(upcomingAt('17:09').to).toBe('1715')
		expect(upcomingAt('17:10').to).toBe('1815')
		expect(upcomingAt('16:54').lampLevel).toBe(0)
		expect(upcomingAt('16:56').lampLevel).toBeGreaterThan(0)
		expect(upcomingAt('23:57')).toMatchObject({ from: 'night', to: 'night' })
	})

	test.each([
		['17:30', ['1500', 'night']],
		['12:00', ['0650', '1715']],
		['22:00', ['1815', '0545']],
		['04:50', ['1815', '0650']],
	] as const)(
		'replaces both images of %s with the ones before and after',
		(time, images) => {
			expect(getSubstituteImages(daylight, toMinuteOfDay(time))).toEqual(images)
		},
	)
})
