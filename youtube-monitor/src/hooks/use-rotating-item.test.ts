import { act, renderHook } from '@testing-library/react'
import { useRotatingItem } from './use-rotating-item'

type Item = { name: string }

const isSame = (a: Item, b: Item) => a.name === b.name
const timing = { holdMs: 1000, fadeMs: 100 }

test('keeps handing out the shown item while new data has the same content', () => {
	vi.useFakeTimers()
	try {
		const shown = { name: '語学' }
		const { result, rerender } = renderHook(
			({ items }) => useRotatingItem(items, isSame, timing),
			{ initialProps: { items: [shown] } },
		)
		rerender({ items: [{ name: '語学' }] })
		act(() => {
			vi.advanceTimersByTime(timing.holdMs)
		})
		expect(result.current).toEqual({ item: shown, isVisible: true })
		expect(result.current.item).toBe(shown)
	} finally {
		vi.useRealTimers()
	}
})
