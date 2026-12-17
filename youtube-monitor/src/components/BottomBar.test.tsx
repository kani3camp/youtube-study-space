import { act, render, screen } from '@testing-library/react'
import { Timestamp } from 'firebase/firestore'
import { resetMeasureContextForTest } from '../hooks/use-measured-text'
import type { WorkNameTrend } from '../types/api'
import BottomBar from './BottomBar'
import { MAX_TREND_GENRES, TREND_FADE_MS, TREND_HOLD_MS } from './TrendBoard'

vi.mock('next-i18next/pages', async () =>
	(await import('../dev/test-translation')).mockTranslationModule(),
)
vi.mock('next/font/google', () => ({
	M_PLUS_Rounded_1c: () => ({ style: { fontFamily: 'mock-font' } }),
	Source_Code_Pro: () => ({ style: { fontFamily: 'mock-code-font' } }),
}))

const trendOf = (...genres: string[]): WorkNameTrend => ({
	ranking: genres.map((genre, index) => ({
		rank: index + 1,
		genre,
		count: 10 - index,
		examples: [`${genre}の例`],
	})),
	ranked_at: Timestamp.fromMillis(0),
})

const memberOnlyPages = [false, false, true, true]

const bar = (
	workNameTrend: WorkNameTrend,
	props: Partial<Parameters<typeof BottomBar>[0]> = {},
) => (
	<BottomBar
		numPeople={25}
		memberOnlyPages={memberOnlyPages}
		currentPageIndex={0}
		workNameTrend={workNameTrend}
		{...props}
	/>
)

/** 作業例の行が、画面上で実際にこの幅になっているものとして測らせる。 */
const mockRowWidth = (initialPx: number) => {
	let widthPx = initialPx
	const observed = new Map<Element, ResizeObserverCallback>()
	vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
		function (this: HTMLElement) {
			const isRow = this.dataset.testid === 'trend-content'
			return { width: isRow ? widthPx : 0 } as DOMRect
		},
	)
	vi.stubGlobal(
		'ResizeObserver',
		class {
			constructor(private readonly callback: ResizeObserverCallback) {}
			observe(element: Element) {
				observed.set(element, this.callback)
			}
			disconnect() {
				for (const [element, callback] of observed) {
					if (callback === this.callback) {
						observed.delete(element)
					}
				}
			}
		},
	)
	const resize = (nextPx: number) => {
		widthPx = nextPx
		act(() => {
			for (const callback of observed.values()) {
				callback([], {} as ResizeObserver)
			}
		})
	}
	return { resize, observed }
}
/** 日本語の見出しのとき、部屋の表示が最も広い場合に残る作業例の行の幅 */
const NOMINAL_ROW_PX = 541

const advance = (ms: number) =>
	act(() => {
		vi.advanceTimersByTime(ms)
	})
const shownText = () => screen.getByTestId('trend-content').textContent
const opacity = () => screen.getByTestId('trend-content').style.opacity

describe('BottomBar work trend', () => {
	beforeEach(() => {
		vi.useFakeTimers()
		mockRowWidth(NOMINAL_ROW_PX)
	})
	afterEach(() => {
		vi.useRealTimers()
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
	})

	test('shows one genre for 10 seconds and then fades to the next', () => {
		render(bar(trendOf('語学', '資格試験')))
		expect(shownText()).toBe('語学10人語学の例')
		expect(opacity()).toBe('1')

		advance(TREND_HOLD_MS - 1)
		expect(opacity()).toBe('1')
		advance(1)
		expect(opacity()).toBe('0')
		expect(shownText()).toContain('語学')

		advance(TREND_FADE_MS)
		expect(opacity()).toBe('1')
		expect(shownText()).toBe('資格試験9人資格試験の例')

		advance(TREND_HOLD_MS)
		advance(TREND_FADE_MS)
		expect(shownText()).toContain('語学')
	})

	test('rotates through at most five genres', () => {
		render(bar(trendOf('一', '二', '三', '四', '五', '六')))
		const seen: (string | null)[] = []
		for (let i = 0; i <= MAX_TREND_GENRES; i++) {
			seen.push(shownText()?.[0] ?? null)
			advance(TREND_HOLD_MS)
			advance(TREND_FADE_MS)
		}
		expect(seen).toEqual(['一', '二', '三', '四', '五', '一'])
	})

	test('a single genre stays without fading', () => {
		render(bar(trendOf('語学')))
		for (let i = 0; i < 3; i++) {
			advance(TREND_HOLD_MS)
			expect(opacity()).toBe('1')
			expect(shownText()).toContain('語学')
		}
	})

	test.each([
		['a second genre', trendOf('語学', '資格試験'), '資格試験9人資格試験の例'],
		[
			'a new count',
			{
				...trendOf('語学'),
				ranking: [{ ...trendOf('語学').ranking[0], count: 20 }],
			},
			'語学20人語学の例',
		],
		['no genres', trendOf(), '集計中です'],
	])(
		'a genre that has stayed for a while moves on to %s',
		(_, nextTrend, shown) => {
			const { rerender } = render(bar(trendOf('語学')))
			advance(TREND_HOLD_MS)
			advance(TREND_HOLD_MS)
			rerender(bar(nextTrend))
			advance(TREND_HOLD_MS)
			expect(opacity()).toBe('0')
			advance(TREND_FADE_MS)
			expect(opacity()).toBe('1')
			expect(shownText()).toBe(shown)
		},
	)

	test('frequent updates neither delay the next genre nor fade the same one', () => {
		const { rerender } = render(bar(trendOf('語学', '資格試験')))
		for (let i = 0; i < 9; i++) {
			advance(TREND_HOLD_MS / 10)
			rerender(bar(trendOf('語学', '資格試験')))
			expect(opacity()).toBe('1')
		}
		advance(TREND_HOLD_MS / 10)
		expect(opacity()).toBe('0')
	})

	test('shows the waiting text without data and the first genre as soon as it arrives', () => {
		const { rerender } = render(bar(trendOf()))
		expect(shownText()).toBe('集計中です')
		advance(TREND_HOLD_MS * 3)
		rerender(bar(trendOf('語学')))
		expect(shownText()).toContain('語学')
	})

	test('keeps the current genre until its turn ends when the data changes', () => {
		const { rerender } = render(bar(trendOf('一', '二', '三', '四')))
		for (let i = 0; i < 3; i++) {
			advance(TREND_HOLD_MS)
			advance(TREND_FADE_MS)
		}
		expect(shownText()).toContain('四')

		rerender(bar(trendOf('五', '六')))
		expect(shownText()).toContain('四')
		advance(TREND_HOLD_MS)
		advance(TREND_FADE_MS)
		expect(shownText()).toMatch(/^[五六]/)
	})

	test('goes back to the waiting text when the data becomes empty', () => {
		const { rerender } = render(bar(trendOf('語学', '資格試験')))
		rerender(bar(trendOf()))
		advance(TREND_HOLD_MS)
		advance(TREND_FADE_MS)
		expect(shownText()).toBe('集計中です')
	})

	test.each([
		['ranking is null', { ranking: null, ranked_at: Timestamp.fromMillis(0) }],
		[
			'examples is null',
			{
				ranking: [{ rank: 1, genre: '語学', count: 2, examples: null }],
				ranked_at: Timestamp.fromMillis(0),
			},
		],
		[
			'ranking contains null and invalid entries',
			{
				ranking: [
					null,
					{ rank: 1, genre: '', count: 2, examples: ['a'] },
					{ rank: 2, genre: '語学', count: 0, examples: ['a'] },
				],
				ranked_at: Timestamp.fromMillis(0),
			},
		],
		['workNameTrend is undefined', undefined],
	])(
		'falls back to the safe waiting text without crashing when %s',
		(_name, malformed) => {
			render(bar(malformed as unknown as WorkNameTrend))
			expect(shownText()).toBe('集計中です')
			expect(document.body.textContent).not.toMatch(/Error|Invalid|TypeError/i)
		},
	)

	test('does not crash when ranked_at is missing', () => {
		const withoutRankedAt = {
			ranking: trendOf('語学').ranking,
		} as unknown as WorkNameTrend
		render(bar(withoutRankedAt))
		expect(shownText()).toBe('語学10人語学の例')
	})
})

const chipTexts = () =>
	screen.queryAllByTestId('trend-chip').map((chip) => chip.textContent)

describe('BottomBar measured chips', () => {
	afterEach(() => {
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
		resetMeasureContextForTest()
	})

	const mockCharWidth = (charWidthPx: number) =>
		vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({
			font: '',
			measureText: (text: string) => ({
				width: [...text].length * charWidthPx,
			}),
		} as unknown as null)

	const trendWith = (genre: string, examples: string[]) => {
		const trend = trendOf(genre)
		trend.ranking[0].examples = examples
		return trend
	}

	test.each([
		[100, ['英単語', 'リスニング']],
		[60, ['英単語', 'リスニング', 'あ'.repeat(20)]],
	])(
		'with %ipx wide characters it shows only whole chips that fit',
		(charWidthPx, shown) => {
			mockRowWidth(NOMINAL_ROW_PX)
			mockCharWidth(charWidthPx)
			render(bar(trendWith('語学', ['英単語', 'リスニング', 'あ'.repeat(20)])))
			expect(chipTexts()).toEqual(shown)
		},
	)

	test('a long genre name does not take room from the chips', () => {
		mockRowWidth(NOMINAL_ROW_PX)
		mockCharWidth(100)
		render(bar(trendWith('あ'.repeat(30), ['英単語', 'リスニング'])))
		expect(chipTexts()).toEqual(['英単語', 'リスニング'])
		expect(screen.getByText('あ'.repeat(30))).toBeInTheDocument()
	})

	test('shows no chip row when not even the first chip fits', () => {
		mockRowWidth(NOMINAL_ROW_PX)
		mockCharWidth(100)
		render(bar(trendWith('語学', ['あ'.repeat(40), '英単語'])))
		expect(screen.queryByTestId('trend-chips')).not.toBeInTheDocument()
		expect(shownText()).toBe('語学10人')
	})

	test('drops whole chips when the board shrinks, and brings them back when it grows', () => {
		const { resize } = mockRowWidth(NOMINAL_ROW_PX)
		mockCharWidth(100)
		render(bar(trendWith('語学', ['英単語', 'リスニング'])))
		expect(chipTexts()).toEqual(['英単語', 'リスニング'])

		resize(150)
		expect(chipTexts()).toEqual(['英単語'])
		resize(70)
		expect(screen.queryByTestId('trend-chips')).not.toBeInTheDocument()
		resize(NOMINAL_ROW_PX)
		expect(chipTexts()).toEqual(['英単語', 'リスニング'])
	})

	test('counts consecutive spaces once, as they are shown on screen', () => {
		mockRowWidth(NOMINAL_ROW_PX)
		mockCharWidth(100)
		const spaced = `英単語${' '.repeat(40)}暗記`
		render(bar(trendWith('語学', [spaced, 'リスニング'])))
		expect(chipTexts()).toEqual([spaced, 'リスニング'])
	})

	test('stops observing the row when the bar goes away', () => {
		const { observed } = mockRowWidth(NOMINAL_ROW_PX)
		const { unmount } = render(bar(trendOf('語学')))
		expect([...observed.keys()]).toEqual([screen.getByTestId('trend-content')])
		unmount()
		expect(observed.size).toBe(0)
	})
})

describe('BottomBar room status', () => {
	test('shows the number of people and a dot for each room', () => {
		render(bar(trendOf(), { currentPageIndex: 1 }))
		expect(screen.getByText('25').parentElement).toHaveTextContent(
			'25人が着席中',
		)
		expect(screen.getByText('ルーム2')).toBeInTheDocument()
		expect(screen.queryByText('メンバー限定')).not.toBeInTheDocument()
		const dots = screen.getAllByTestId('room-dot')
		expect(dots.map((dot) => dot.hasAttribute('aria-current'))).toEqual([
			false,
			true,
			false,
			false,
		])
	})

	test('a member room continues the numbering and says members only', () => {
		render(bar(trendOf(), { currentPageIndex: 2 }))
		expect(screen.getByText('ルーム3')).toBeInTheDocument()
		expect(screen.getByText('メンバー限定')).toBeInTheDocument()
	})
})
