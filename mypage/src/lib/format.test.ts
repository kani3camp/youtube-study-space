import { describe, expect, it } from 'vitest'
import { formatShortDuration, formatWorkSeconds } from './format'

describe('work time display', () => {
	it('floors only after summing seconds', () => {
		expect(formatWorkSeconds(31 + 31)).toBe('0時間 1分')
		expect(formatWorkSeconds(3659)).toBe('1時間 0分')
	})
	it('distinguishes a successful zero from unavailable data', () => {
		expect(formatWorkSeconds(0)).toBe('0時間 0分')
		expect(formatWorkSeconds(null)).toBe('取得できません')
	})
})

describe('short duration display', () => {
	it.each([
		[null, '取得できません'],
		[0, '0分'],
		[59, '1分未満'],
		[60, '1分'],
		[3599, '59分'],
		[3600, '1時間'],
		[3660, '1時間 1分'],
	])('shows %s seconds as %s', (seconds, text) => {
		expect(formatShortDuration(seconds)).toBe(text)
	})
})
