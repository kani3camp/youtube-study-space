import { act, render, screen } from '@testing-library/react'
import RecoveringErrorBoundary, {
	RENDER_RETRY_BASE_DELAY_MS,
	RENDER_RETRY_MAX_DELAY_MS,
} from './RecoveringErrorBoundary'

const broken = { current: true }
const renders = vi.fn()
const Fragile = () => {
	renders()
	if (broken.current) {
		throw new Error('broken')
	}
	return <div>fragile</div>
}

describe('RecoveringErrorBoundary', () => {
	beforeEach(() => {
		broken.current = true
		renders.mockClear()
		vi.useFakeTimers()
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
	})
	afterEach(() => {
		vi.useRealTimers()
		vi.restoreAllMocks()
	})
	const renderFragile = () =>
		render(
			<>
				<div>neighbor</div>
				<RecoveringErrorBoundary name="fragile" fallback={<div>fallback</div>}>
					<Fragile />
				</RecoveringErrorBoundary>
			</>,
		)

	test('keeps the neighbors and shows the part again once it can be rendered', () => {
		renderFragile()
		expect(screen.getByText('neighbor')).toBeVisible()
		expect(screen.getByText('fallback')).toBeVisible()

		broken.current = false
		act(() => {
			vi.advanceTimersByTime(RENDER_RETRY_MAX_DELAY_MS)
		})
		expect(screen.getByText('fragile')).toBeVisible()
		expect(screen.queryByText('fallback')).not.toBeInTheDocument()
	})

	test('spaces out the retries while the part stays broken', () => {
		renderFragile()
		renders.mockClear()
		act(() => {
			vi.advanceTimersByTime(60 * 60_000)
		})
		expect(renders).toHaveBeenCalled()
		// React は失敗した描画を1回やり直すため、描き直し1回につき数回呼ばれる。
		expect(renders.mock.calls.length).toBeLessThan(4 * 70)
		expect(screen.getByText('fallback')).toBeVisible()
	})

	test('waits only the first delay again after working for a while', () => {
		const ui = () => (
			<RecoveringErrorBoundary name="fragile">
				<Fragile />
			</RecoveringErrorBoundary>
		)
		const { rerender } = render(ui())
		act(() => {
			vi.advanceTimersByTime(10 * RENDER_RETRY_MAX_DELAY_MS)
		})
		broken.current = false
		act(() => {
			vi.advanceTimersByTime(10 * RENDER_RETRY_MAX_DELAY_MS)
		})
		expect(screen.getByText('fragile')).toBeVisible()

		broken.current = true
		rerender(ui())
		expect(screen.queryByText('fragile')).not.toBeInTheDocument()
		broken.current = false
		act(() => {
			vi.advanceTimersByTime(RENDER_RETRY_BASE_DELAY_MS)
		})
		expect(screen.getByText('fragile')).toBeVisible()
	})

	test('keeps the long delay when the part breaks again soon after a retry', () => {
		const ui = () => (
			<RecoveringErrorBoundary name="fragile">
				<Fragile />
			</RecoveringErrorBoundary>
		)
		const { rerender } = render(ui())
		act(() => {
			vi.advanceTimersByTime(10 * RENDER_RETRY_MAX_DELAY_MS)
		})
		broken.current = false
		act(() => {
			vi.advanceTimersByTime(RENDER_RETRY_MAX_DELAY_MS)
		})
		broken.current = true
		rerender(ui())
		broken.current = false
		act(() => {
			vi.advanceTimersByTime(RENDER_RETRY_BASE_DELAY_MS)
		})
		expect(screen.queryByText('fragile')).not.toBeInTheDocument()
	})

	test('stops retrying after unmount', () => {
		const { unmount } = renderFragile()
		unmount()
		renders.mockClear()
		vi.advanceTimersByTime(60 * 60_000)
		expect(renders).not.toHaveBeenCalled()
	})
})
