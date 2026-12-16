import { act, renderHook } from '@testing-library/react'
import { CONTRAST_BRIDGE_DURATION_MS, useTimeTheme } from './use-time-theme'

const routerMock = vi.hoisted(() => ({
	isReady: true,
	query: {} as Record<string, string | string[] | undefined>,
}))

vi.mock('next/router', () => ({
	useRouter: () => routerMock,
}))

describe('useTimeTheme', () => {
	beforeEach(() => {
		vi.useFakeTimers()
		vi.setSystemTime(new Date('2026-08-01T00:00:00Z'))
		vi.stubEnv('NEXT_PUBLIC_DEBUG', 'true')
		routerMock.isReady = true
		routerMock.query = {}
	})

	afterEach(() => {
		vi.useRealTimers()
		vi.unstubAllEnvs()
	})

	test('waits for the router before applying a query theme', () => {
		routerMock.isReady = false
		routerMock.query = { timeTheme: 'night' }
		const { result, rerender } = renderHook(() => useTimeTheme())
		expect(result.current).toEqual({
			timeTheme: 'day',
			textTone: 'dark',
			contrastBridge: false,
		})

		routerMock.isReady = true
		rerender()
		expect(result.current).toEqual({
			timeTheme: 'night',
			textTone: 'dark',
			contrastBridge: true,
		})
	})

	test('holds the previous text tone during a contrast bridge and commits it after 15 seconds', () => {
		routerMock.query = { timeTheme: 'day' }
		const { result, rerender } = renderHook(() => useTimeTheme())
		expect(result.current.timeTheme).toBe('day')

		routerMock.query = { timeTheme: 'night' }
		rerender()
		expect(result.current).toEqual({
			timeTheme: 'night',
			textTone: 'dark',
			contrastBridge: true,
		})

		act(() => {
			vi.advanceTimersByTime(CONTRAST_BRIDGE_DURATION_MS - 1)
		})
		expect(result.current.textTone).toBe('dark')
		expect(result.current.contrastBridge).toBe(true)

		act(() => {
			vi.advanceTimersByTime(1)
		})
		expect(result.current).toEqual({
			timeTheme: 'night',
			textTone: 'light',
			contrastBridge: false,
		})
	})

	test('re-evaluates the automatic theme on the 30 second interval', () => {
		const { result } = renderHook(() => useTimeTheme())
		expect(result.current.timeTheme).toBe('dawn')

		vi.setSystemTime(new Date('2026-08-01T01:00:00Z'))
		act(() => {
			vi.advanceTimersByTime(30_000)
		})

		expect(result.current).toEqual({
			timeTheme: 'day',
			textTone: 'dark',
			contrastBridge: false,
		})
	})
})
