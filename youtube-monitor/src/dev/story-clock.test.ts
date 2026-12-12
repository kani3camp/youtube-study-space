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
