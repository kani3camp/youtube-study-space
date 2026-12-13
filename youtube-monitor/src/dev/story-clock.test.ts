import { startStoryClock } from './story-clock'

test('shows the same wall clock time in any time zone and restores Date', () => {
	const RealDate = Date
	const restore = startStoryClock('2026-12-12T10:42:20')
	const now = new Date()
	expect([now.getDate(), now.getHours(), now.getMinutes()]).toEqual([
		12, 10, 42,
	])
	expect(new Date(0).getTime()).toBe(0)
	expect(now).toBeInstanceOf(RealDate)

	restore()
	expect(Date).toBe(RealDate)
})

test.each(['20261', '104220', '2026-12-12T10:27:'])(
	'uses the real time while the input is incomplete: %s',
	(startsAt) => {
		const realNow = Date.now()
		const restore = startStoryClock(startsAt)
		expect(Math.abs(Date.now() - realNow)).toBeLessThan(1000)
		restore()
	},
)

test('recovers after an unreadable time, whatever order the cleanups run in', () => {
	const RealDate = Date
	const restoreFirst = startStoryClock('2026-12-12T10:27:')
	expect(Number.isNaN(Date.now())).toBe(false)

	const restoreSecond = startStoryClock('2026-12-12T10:27:20')
	restoreFirst()
	expect(new Date().getMinutes()).toBe(27)

	restoreSecond()
	expect(Date).toBe(RealDate)
})
