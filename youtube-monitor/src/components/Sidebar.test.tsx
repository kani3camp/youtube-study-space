import { act, render, screen } from '@testing-library/react'
import BgmLabel from './BgmLabel'
import { colorBarLabels } from './ColorBar'
import Sidebar from './Sidebar'

vi.mock('next-i18next/pages', async () =>
	(await import('../dev/test-translation')).mockTranslationModule(),
)
vi.mock('next/image', () => ({ default: () => null }))
vi.mock('next/font/google', () => ({
	M_PLUS_Rounded_1c: () => ({ style: { fontFamily: 'mock-font' } }),
	Source_Code_Pro: () => ({ style: { fontFamily: 'mock-code-font' } }),
}))

const renderAt = (time: Date) => {
	vi.setSystemTime(time)
	return render(
		<Sidebar menuItems={[]} bgm={<BgmLabel title="曲名" artist="作者" />} />,
	)
}

describe('Sidebar', () => {
	beforeEach(() => {
		vi.useFakeTimers()
	})
	afterEach(() => {
		vi.useRealTimers()
	})

	test('shows the date without the year, the work state, and the next break', () => {
		renderAt(new Date(2026, 11, 12, 10, 27, 20))
		expect(screen.getByText('12月12日（土）')).toBeInTheDocument()
		expect(screen.getByText('10:27')).toBeInTheDocument()
		expect(screen.getByText('作業')).toBeInTheDocument()
		expect(screen.getByText('12:40')).toBeInTheDocument()
		expect(screen.getByText('次は休憩 5分')).toBeInTheDocument()
	})

	test('switches only the timer to the break color when a break starts', () => {
		renderAt(new Date(2026, 11, 12, 10, 39, 59))
		const usesBreakColor = (element: Element) =>
			element.getAttribute('style')?.includes('--monitor-break)') ||
			element.getAttribute('stroke')?.includes('--monitor-break)')
		const breakColored = () =>
			[...document.querySelectorAll('*')].filter(usesBreakColor)
		expect(breakColored()).toEqual([])

		act(() => {
			vi.advanceTimersByTime(1000)
		})
		expect(screen.getByText('5:00')).toBeInTheDocument()
		expect(breakColored()).toEqual([
			screen.getByTestId('timer-progress'),
			screen.getByText('休憩'),
		])
	})

	test('draws the remaining time as one continuous arc', () => {
		renderAt(new Date(2026, 11, 12, 10, 27, 30))
		const progress = screen.getByTestId('timer-progress')
		expect(progress).toHaveAttribute('pathLength', '100')
		expect(progress).toHaveAttribute('stroke-dasharray', '50 200')
	})

	test('shows the bare join command, an optional task example, and the leave command', () => {
		renderAt(new Date(2026, 11, 12, 10, 27, 20))
		expect(screen.getByText('チャットで参加')).toBeInTheDocument()
		const [enterCommand, exampleCommand] = screen.getAllByText('!in')
		expect(enterCommand.parentElement).toHaveTextContent(/^!in$/)
		expect(exampleCommand.closest('p')).toHaveTextContent(
			/^作業名も書けます（例：!in 数学）$/,
		)
		expect(exampleCommand.parentElement).toHaveStyle({
			display: 'inline-flex',
			gap: '0.5em',
		})
		expect(screen.getByText('!out').parentElement).toHaveTextContent(
			'退室は !out',
		)
	})

	test('draws the leave command as a chip in the command color', () => {
		renderAt(new Date(2026, 11, 12, 10, 27, 20))
		// jsdom は var() を含む枠線を読み取れないため、反映されたスタイル規則の文字列で確かめる
		const chip = screen.getByText('!out')
		expect(chip).toHaveStyle({ display: 'inline-block' })
		const rules = [...document.styleSheets]
			.flatMap((sheet) => [...sheet.cssRules])
			.map((rule) => rule.cssText)
			.filter((text) =>
				[...chip.classList].some((name) => text.includes(`.${name}`)),
			)
			.join('')
		expect(rules).toContain('border: 2px solid var(--monitor-command)')
		expect(rules).toContain('background-color: var(--monitor-surface)')
	})
})

test('color bar labels sit on the left edge of the color that starts there', () => {
	expect(
		colorBarLabels.map(({ hours, leftPercent }) => [
			hours,
			Math.round(leftPercent * 100) / 100,
		]),
	).toEqual([
		[0, 0],
		[20, 20],
		[70, 40],
		[200, 60],
		[500, 80],
		[1000, 93.33],
	])
})
