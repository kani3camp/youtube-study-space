import { act, renderHook } from '@testing-library/react'
import { useMinuteOfDay } from './use-minute-of-day'

const routerMock = vi.hoisted(() => ({
	query: {} as Record<string, string>,
}))

vi.mock('next/compat/router', () => ({ useRouter: () => routerMock }))
vi.mock('../lib/constants', () => ({ isDebugEnabled: () => true }))

describe('useMinuteOfDay', () => {
	beforeEach(() => {
		vi.useFakeTimers()
		routerMock.query = {}
	})

	afterEach(() => {
		vi.useRealTimers()
	})

	test('follows the minutes of Japan time across midnight', () => {
		// 日本時間の23:59
		vi.setSystemTime(new Date('2026-08-01T14:59:40Z'))
		const { result, unmount } = renderHook(() => useMinuteOfDay())
		expect(result.current).toBe(23 * 60 + 59)

		act(() => {
			vi.advanceTimersByTime(30_000)
		})
		expect(result.current).toBe(0)

		unmount()
		expect(vi.getTimerCount()).toBe(0)
	})

	test('uses a time that matches the theme fixed for checking', () => {
		routerMock.query = { timeTheme: 'night' }
		const { result } = renderHook(() => useMinuteOfDay())
		expect(result.current).toBe(21 * 60)
	})
})
