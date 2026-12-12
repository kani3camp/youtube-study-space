import { act, render, screen } from '@testing-library/react'
import type { Menu } from '../types/api'
import MenuDisplay from './MenuDisplay'

vi.mock('next/image', () => ({ default: () => null }))
vi.mock('next/font/google', () => ({
	M_PLUS_Rounded_1c: () => ({ style: { fontFamily: 'mock-font' } }),
	Source_Code_Pro: () => ({ style: { fontFamily: 'mock-code-font' } }),
}))

const menuItems: Menu[] = ['品1', '品2', '品3'].map((name, index) => ({
	code: `item-${index}`,
	name,
	image: '',
}))

const visibleNames = () =>
	menuItems
		.map(({ name }) => name)
		.filter(
			(name) =>
				screen.queryByText(name)?.closest('[style*="display: none"]') === null,
		)

describe('MenuDisplay', () => {
	beforeEach(() => {
		vi.useFakeTimers()
	})
	afterEach(() => {
		vi.useRealTimers()
	})

	test('shows the first pair immediately and turns the page every 5 seconds', () => {
		render(<MenuDisplay menuItems={menuItems} />)
		expect(visibleNames()).toEqual(['品1', '品2'])

		act(() => {
			vi.advanceTimersByTime(4999)
		})
		expect(visibleNames()).toEqual(['品1', '品2'])
		act(() => {
			vi.advanceTimersByTime(1)
		})
		expect(visibleNames()).toEqual(['品3'])
		act(() => {
			vi.advanceTimersByTime(5000)
		})
		expect(visibleNames()).toEqual(['品1', '品2'])
	})

	test('keeps showing a pair when items are removed while the last page is open', () => {
		const { rerender } = render(<MenuDisplay menuItems={menuItems} />)
		act(() => {
			vi.advanceTimersByTime(5000)
		})
		rerender(<MenuDisplay menuItems={menuItems.slice(0, 2)} />)
		expect(visibleNames()).toEqual(['品1', '品2'])
	})
})
