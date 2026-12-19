import { getRoomNightLightGains, ROOM_NIGHT_LIGHT } from './room-night-light'

describe('the weak light of the whole room at night', () => {
	test('brightens every color a little, warmer colors more', () => {
		const [red, green, blue] = getRoomNightLightGains()
		expect(blue).toBeGreaterThan(1)
		expect(green).toBeGreaterThan(blue)
		expect(red).toBeGreaterThan(green)
	})

	test('stays weak enough to keep the night and the lights of occupied seats standing out', () => {
		expect(ROOM_NIGHT_LIGHT.level).toBeGreaterThan(0)
		expect(ROOM_NIGHT_LIGHT.level).toBeLessThanOrEqual(1)
		for (const gain of getRoomNightLightGains()) {
			expect(gain).toBeLessThanOrEqual(1.3)
		}
	})

	test('computes the brightness of color-dodge at the given strength', () => {
		expect(getRoomNightLightGains({ color: '#808080', level: 1 })).toEqual(
			[255 / 127, 255 / 127, 255 / 127].map((gain) => expect.closeTo(gain, 5)),
		)
		expect(getRoomNightLightGains({ color: '#402810', level: 0 })).toEqual([
			1, 1, 1,
		])
	})
})
