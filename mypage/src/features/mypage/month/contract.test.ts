import { describe, expect, it } from 'vitest'
import current from '../../../../../docs/mypage/fixtures/month/current.json'
import limit from '../../../../../docs/mypage/fixtures/month/limit-exceeded.json'
import { daysInMonth, parseMonth, shiftMonth } from './contract'
import { syntheticMonth } from './fixture'

describe('month response contract', () => {
	it('accepts the server fixtures as they are', () => {
		expect(parseMonth(structuredClone(current), null)).toEqual(current)
		expect(parseMonth(structuredClone(limit), null)).toEqual(limit)
		const past = syntheticMonth(
			'2026-09',
			{ 3: [['20:00', '21:00', '読書']] },
			{ currentMonth: '2026-10' },
		)
		expect(parseMonth(structuredClone(past), '2026-09')).toEqual(past)
	})

	it.each<[string, (value: typeof current) => void]>([
		['another month', (v) => (v.month = '2026-09')],
		['an unknown timezone', (v) => (v.timezone = 'UTC')],
		['a skipped day', (v) => v.days.splice(2, 1)],
		['a date outside the month', (v) => (v.days[0].date = '2026-09-30')],
		['a negative duration', (v) => (v.days[0].segments[0].durationSec = -1)],
		['a fractional total', (v) => (v.total.workSec = 0.5)],
		['a break with a name', (v) => (v.days[4].segments[0].workName = '休憩')],
		[
			'a work segment without a name',
			(v) => (v.days[0].segments[0].workName = null),
		],
		['a broken time', (v) => (v.days[0].segments[0].startedAt = 'yesterday')],
		['no days', (v) => (v.days = [])],
		[
			'a missing count of days',
			(v) => (v.activeDays = null as unknown as number),
		],
		[
			'a partial month with a total',
			(v) => {
				v.availability = 'partial'
				v.reasonCode = 'DATA_INCONSISTENT' as unknown as null
			},
		],
	])('rejects %s instead of showing it as zero', (_name, change) => {
		const value = structuredClone(current)
		change(value)
		expect(() => parseMonth(value, null)).toThrow('MyPage request failed')
	})

	it('rejects a month other than the requested one', () => {
		expect(() => parseMonth(structuredClone(current), '2026-09')).toThrow()
	})

	it('moves across years and leap months', () => {
		expect(shiftMonth('2027-01', -1)).toBe('2026-12')
		expect(shiftMonth('2026-12', 1)).toBe('2027-01')
		expect([
			daysInMonth('2027-02'),
			daysInMonth('2028-02'),
			daysInMonth('2026-12'),
		]).toEqual([28, 29, 31])
	})
})
