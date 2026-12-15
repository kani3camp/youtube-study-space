import { act, renderHook } from '@testing-library/react'
import { monitorFadeSeconds } from '../lib/monitor-palette'
import { useBridgeExit } from './use-bridge-exit'

describe('useBridgeExit', () => {
	beforeEach(() => {
		vi.useFakeTimers()
	})
	afterEach(() => {
		vi.useRealTimers()
	})

	test('stays true from the end of the bridge until the surfaces finish fading', () => {
		const { result, rerender } = renderHook(useBridgeExit, {
			initialProps: false,
		})
		expect(result.current).toBe(false)

		rerender(true)
		expect(result.current).toBe(false)

		rerender(false)
		expect(result.current).toBe(true)
		act(() => {
			vi.advanceTimersByTime(monitorFadeSeconds * 1000 - 1)
		})
		expect(result.current).toBe(true)
		act(() => {
			vi.advanceTimersByTime(1)
		})
		expect(result.current).toBe(false)
	})

	test('yields to a new bridge that starts while exiting', () => {
		const { result, rerender } = renderHook(useBridgeExit, {
			initialProps: true,
		})
		rerender(false)
		expect(result.current).toBe(true)
		rerender(true)
		expect(result.current).toBe(false)
	})
})
