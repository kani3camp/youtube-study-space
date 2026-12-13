import { formatMonitorDate, formatMonitorTime } from './monitor-date'

test.each([
	['ja', '12月12日（土）'],
	['en', 'Sat, Dec 12'],
	['ko', '12월 12일 (토)'],
	['zh-Hant', '12月12日（週六）'],
])('the date has a weekday and no year in %s', (locale, expected) => {
	expect(formatMonitorDate(new Date(2026, 11, 12), locale)).toBe(expected)
})

test('the time keeps two digits only for minutes', () => {
	expect(formatMonitorTime(new Date(2026, 11, 12, 6, 7))).toBe('6:07')
	expect(formatMonitorTime(new Date(2026, 11, 12, 0, 0))).toBe('0:00')
})
