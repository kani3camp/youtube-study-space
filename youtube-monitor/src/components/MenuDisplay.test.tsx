import { act, render, screen } from '@testing-library/react'
import { expectWideGap } from '../dev/expect-wide-gap'
import type { Menu } from '../types/api'
import MenuDisplay from './MenuDisplay'

vi.mock('next/image', () => ({ default: () => null }))
vi.mock('next/font/google', () => ({
	M_PLUS_Rounded_1c: () => ({ style: { fontFamily: 'mock-font' } }),
	Source_Code_Pro: () => ({ style: { fontFamily: 'mock-code-font' } }),
}))

const menuItems: Menu[] = ['品1', '品2', '品3', '品4', '品5', '品6'].map(
	(name, index) => ({
		code: `item-${index}`,
		name,
		image: '',
	}),
)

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

	const nextPage = () =>
		act(() => {
			vi.advanceTimersByTime(5000)
		})

	test('shows the first pair immediately and turns the page every 5 seconds', () => {
		render(<MenuDisplay menuItems={menuItems.slice(0, 3)} />)
		expect(visibleNames()).toEqual(['品1', '品2'])

		act(() => {
			vi.advanceTimersByTime(4999)
		})
		expect(visibleNames()).toEqual(['品1', '品2'])
		act(() => {
			vi.advanceTimersByTime(1)
		})
		expect(visibleNames()).toEqual(['品3'])
		nextPage()
		expect(visibleNames()).toEqual(['品1', '品2'])
	})

	test('restarts from the first page when the open page disappears', () => {
		const { rerender } = render(<MenuDisplay menuItems={menuItems} />)
		nextPage()
		nextPage()
		expect(visibleNames()).toEqual(['品5', '品6'])

		rerender(<MenuDisplay menuItems={menuItems.slice(0, 4)} />)
		expect(visibleNames()).toEqual(['品1', '品2'])
		nextPage()
		expect(visibleNames()).toEqual(['品3', '品4'])
	})

	test('starts from the first page when items come back after being empty', () => {
		const { rerender } = render(<MenuDisplay menuItems={menuItems} />)
		nextPage()
		rerender(<MenuDisplay menuItems={[]} />)
		expect(visibleNames()).toEqual([])
		rerender(<MenuDisplay menuItems={menuItems} />)
		expect(visibleNames()).toEqual(['品1', '品2'])
	})

	test.each([0, 1])('keeps showing %i items as time passes', (count) => {
		const items = menuItems.slice(0, count)
		render(<MenuDisplay menuItems={items} />)
		nextPage()
		nextPage()
		expect(visibleNames()).toEqual(items.map(({ name }) => name))
	})

	test.each([
		['短い名前', 24],
		['少し長いメニュー名', 16],
		['16pxまで縮めても入らないとても長いメニュー名', 16],
	])('shows the name "%s" at %ipx', (name, sizePx) => {
		render(<MenuDisplay menuItems={[{ code: 'item', name, image: '' }]} />)
		expect(screen.getByText(name).style.fontSize).toBe(`${sizePx}px`)
	})

	test('separates !order and the item number by more than a space', () => {
		render(<MenuDisplay menuItems={menuItems.slice(0, 2)} />)
		const orderCommands = screen.getAllByText('!order')
		expect(
			orderCommands.map((command) => command.nextElementSibling?.textContent),
		).toEqual(['1', '2'])
		for (const command of orderCommands) {
			expectWideGap(command.parentElement, 'flex')
		}
	})

	describe('numbers written in the catalog', () => {
		const numbered = (...numbers: number[]): Menu[] =>
			numbers.map((number) => ({
				code: `item-${number}`,
				name: `品${number}`,
				image: '',
				number,
			}))
		const shownNumbers = () =>
			screen
				.getAllByText('!order')
				.filter(
					(command) => command.closest('[style*="display: none"]') === null,
				)
				.map((command) => command.nextElementSibling?.textContent)

		test('shows the written numbers, not the position, including gaps and three digits', () => {
			render(<MenuDisplay menuItems={numbered(3, 40, 116, 117)} />)
			expect(shownNumbers()).toEqual(['3', '40'])
			nextPage()
			expect(shownNumbers()).toEqual(['116', '117'])
		})

		test('pairs an odd last item with its own number and an empty slot', () => {
			render(<MenuDisplay menuItems={numbered(2, 9, 100)} />)
			nextPage()
			expect(shownNumbers()).toEqual(['100'])
		})

		test('shows an empty menu without error when nothing is on sale', () => {
			render(<MenuDisplay menuItems={[]} />)
			expect(screen.queryAllByText('!order')).toEqual([])
			nextPage()
			expect(screen.queryAllByText('!order')).toEqual([])
		})
	})
})
