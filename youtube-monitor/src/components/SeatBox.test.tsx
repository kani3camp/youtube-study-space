import { act, render, screen } from '@testing-library/react'
import type { Timestamp } from 'firebase/firestore'
import type { ComponentPropsWithoutRef } from 'react'
import { resetMeasureContextForTest } from '../hooks/use-measured-text'
import type { Seat, SeatAppearance } from '../types/api'
import SeatBox, { type SeatProps } from './SeatBox'

vi.mock('next-i18next/pages', async () =>
	(await import('../dev/test-translation')).mockTranslationModule(),
)

vi.mock('next/font/google', () => ({
	M_PLUS_Rounded_1c: vi.fn(() => ({
		style: { fontFamily: 'M PLUS Rounded 1c' },
		className: 'mock-font-class',
	})),
	Source_Code_Pro: vi.fn(() => ({
		style: { fontFamily: 'mock-source-code-pro' },
		className: 'mock-source-code-pro-class',
	})),
}))

vi.mock('next/image', () => ({
	__esModule: true,
	default: (props: ComponentPropsWithoutRef<'img'>) => {
		const { alt, src } = props
		return (
			<span
				role="img"
				aria-label={alt}
				data-next-image=""
				data-src={typeof src === 'string' ? src : ''}
			/>
		)
	},
}))

function createBaseSeat(): Seat & { appearance: SeatAppearance } {
	const timestamp = {} as Timestamp
	return {
		seat_id: 123,
		user_id: 'user1',
		user_display_name: 'ユーザー名',
		work_name: '作業内容',
		entered_at: timestamp,
		until: timestamp,
		appearance: {
			schema_version: 2,
			top_bar_color: '#5BD27D',
			num_stars: 0,
		},
		menu_code: '',
		state: 'work',
		current_state_started_at: timestamp,
		current_state_until: timestamp,
		cumulative_work_sec: 0,
		daily_cumulative_work_sec: 0,
		user_profile_image_url: '',
	}
}

function createBaseProps(overrides: Partial<SeatProps> = {}): SeatProps {
	return {
		globalSeatId: 123,
		isUsed: true,
		memberOnly: false,
		hoursRemaining: 0,
		minutesRemaining: 10,
		hoursElapsed: 1,
		minutesElapsed: 63,
		elapsedRatio: 63 / 73,
		processingSeat: createBaseSeat(),
		seatPosition: { x: 0, y: 0, rotate: 0 },
		seatShape: { widthPx: 140, heightPx: 100 },
		menuImageMap: new Map<string, string>(),
		...overrides,
	}
}

const renderSeat = (
	seat: Partial<Omit<Seat, 'appearance'>> & {
		appearance?: Partial<Seat['appearance']>
	} = {},
	props: Partial<SeatProps> = {},
) => {
	const base = createBaseSeat()
	return render(
		<SeatBox
			{...createBaseProps({
				...props,
				processingSeat: {
					...base,
					...seat,
					appearance: { ...base.appearance, ...seat.appearance },
				},
			})}
		/>,
	)
}

const memberSeat: Partial<SeatProps> = {
	memberOnly: true,
	seatShape: { widthPx: 230, heightPx: 150 },
}

describe('SeatBox text fitting', () => {
	afterEach(() => {
		vi.restoreAllMocks()
		Reflect.deleteProperty(document, 'fonts')
		resetMeasureContextForTest()
	})

	test('measures again when a web font finishes loading', () => {
		const fonts = new EventTarget()
		Object.defineProperty(document, 'fonts', {
			configurable: true,
			value: fonts,
		})
		let charWidthPx = 100
		vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({
			font: '',
			measureText: (text: string) => ({ width: text.length * charWidthPx }),
		} as unknown as null)

		renderSeat({ work_name: 'コーディング' })
		const workName = screen.getByTestId('seat-work-name')
		expect(workName.style.fontSize).toBe('calc(21px * var(--seat-scale))')

		charWidthPx = 80
		act(() => {
			fonts.dispatchEvent(new Event('loadingdone'))
		})
		expect(workName.style.fontSize).toBe('calc(26px * var(--seat-scale))')
	})

	test('keeps a two-line work name on a member seat small enough to clear the progress bar', () => {
		vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({
			font: '',
			measureText: (text: string) => ({ width: text.length * 100 }),
		} as unknown as null)

		renderSeat({ work_name: 'aaaaaaa bbbbbbb' }, memberSeat)

		// 文字数が少なく、上限の大きさでも2行に収まる作業名。名前の下端が進み具合の線に近づかない大きさまで。
		expect(screen.getByTestId('seat-work-name').style.fontSize).toBe(
			'calc(22px * var(--seat-scale))',
		)
	})

	test.each([
		['a general seat', {}],
		['a member seat', memberSeat],
	])(
		'leaves room for the descenders on %s, without moving the texts or showing a hidden third line',
		(_, seatProps) => {
			// 2行に収まる作業名でも、scrollHeight は文字の高さの分だけ少し大きい。
			const scrollHeight = vi
				.spyOn(Element.prototype, 'scrollHeight', 'get')
				.mockReturnValue(64)
			vi.spyOn(Element.prototype, 'clientHeight', 'get').mockReturnValue(61)
			const { unmount } = renderSeat(
				{ user_display_name: 'gypqj', work_name: 'typing' },
				seatProps,
			)
			for (const text of [
				screen.getByText('gypqj'),
				screen.getByTestId('seat-work-name'),
			]) {
				const { paddingBottom, marginBottom } = getComputedStyle(text)
				expect(Number.parseFloat(paddingBottom)).toBeGreaterThan(0)
				expect(marginBottom).toBe(`-${paddingBottom}`)
			}
			unmount()

			scrollHeight.mockReturnValue(92)
			renderSeat(
				{ work_name: 'データベーススペシャリスト試験の午後問題' },
				seatProps,
			)
			const { paddingBottom } = getComputedStyle(
				screen.getByTestId('seat-work-name'),
			)
			expect(Number.parseFloat(paddingBottom)).toBe(0)
		},
	)

	test.each([
		['a truncated work name on a general seat', 92, {}, true],
		['a work name that fits on a general seat', 64, {}, false],
		['a truncated work name on a member seat', 92, memberSeat, false],
	])(
		'leaves room for the ellipsis only for %s',
		(_, height, props, hasRoom) => {
			vi.spyOn(Element.prototype, 'scrollHeight', 'get').mockReturnValue(height)
			vi.spyOn(Element.prototype, 'clientHeight', 'get').mockReturnValue(61)
			renderSeat({ work_name: '応用情報技術者試験の午後問題を演習する' }, props)
			const { paddingRight } = getComputedStyle(
				screen.getByTestId('seat-work-name'),
			)
			expect((Number.parseFloat(paddingRight) || 0) > 0).toBe(hasRoom)
		},
	)

	test('stops measuring after the person leaves', () => {
		const fonts = new EventTarget()
		Object.defineProperty(document, 'fonts', {
			configurable: true,
			value: fonts,
		})
		const added = vi.spyOn(fonts, 'addEventListener')
		const removed = vi.spyOn(fonts, 'removeEventListener')
		const { rerender } = renderSeat()
		expect(added).toHaveBeenCalled()

		rerender(<SeatBox {...createBaseProps({ isUsed: false })} />)
		expect(removed).toHaveBeenCalledTimes(added.mock.calls.length)
	})

	test.each(['', ' ', '　'])(
		'makes the name larger when the work name is "%s"',
		(work_name) => {
			const { unmount } = renderSeat({ user_display_name: 'そら' })
			expect(screen.getByText('そら').parentElement?.style.fontSize).toBe(
				'calc(18px * var(--seat-scale))',
			)
			unmount()

			renderSeat({ user_display_name: 'そら', work_name })
			expect(screen.queryByTestId('seat-work-name')).not.toBeInTheDocument()
			expect(screen.getByText('そら').parentElement?.style.fontSize).toBe(
				'calc(23px * var(--seat-scale))',
			)
		},
	)

	test('uses the whole width of a seat wider than the standard one', () => {
		renderSeat(
			{ work_name: 'あいうえおかきく' },
			{ seatShape: { widthPx: 280, heightPx: 100 } },
		)
		expect(screen.getByTestId('seat-work-name').style.fontSize).toBe(
			'calc(27px * var(--seat-scale))',
		)
	})

	test.each([
		[{ widthPx: 140, heightPx: 100 }, '1'],
		[{ widthPx: 280, heightPx: 200 }, '2'],
		[{ widthPx: 280, heightPx: 100 }, '1'],
	])('scales the card to the seat frame %o', (seatShape, scale) => {
		const { container } = renderSeat({}, { seatShape })
		const card = container.firstElementChild as HTMLElement
		expect(card.style.getPropertyValue('--seat-scale')).toBe(scale)
		expect(card.style.width).toBe(`${seatShape.widthPx}px`)
		expect(card.style.height).toBe(`${seatShape.heightPx}px`)
	})
})

describe('SeatBox break', () => {
	const breakLabel = '休憩中'

	test('shows the label on a seat without stars', () => {
		renderSeat({ state: 'break', work_name: '資格' })
		expect(screen.getByText(breakLabel)).toBeInTheDocument()
		expect(screen.getByText('資格')).toBeInTheDocument()
	})

	test('shows only the leaf next to the stars on a general seat', () => {
		renderSeat({ state: 'break', appearance: { num_stars: 12 } })
		expect(screen.queryByText(breakLabel)).not.toBeInTheDocument()
		expect(screen.getByLabelText(breakLabel)).toBeInTheDocument()
		expect(screen.getByText('★×12')).toBeInTheDocument()
	})

	test('shows the label next to the stars on a member seat', () => {
		renderSeat({ state: 'break', appearance: { num_stars: 12 } }, memberSeat)
		expect(screen.getByText(breakLabel)).toBeInTheDocument()
		expect(screen.getByText('★×12')).toBeInTheDocument()
	})

	test.each([false, true])(
		'keeps the ordered menu item on a break (member: %s)',
		(memberOnly) => {
			const menuImageMap = new Map([['coffee', '/images/menu_default.svg']])
			const props = { ...(memberOnly ? memberSeat : {}), menuImageMap }
			const { unmount } = renderSeat({ menu_code: 'coffee' }, props)
			expect(screen.getByLabelText('menu item')).toBeInTheDocument()
			unmount()

			renderSeat({ menu_code: 'coffee', state: 'break' }, props)
			expect(screen.getByLabelText('menu item')).toBeInTheDocument()
		},
	)

	test.each([false, true])(
		'shows no menu item when nothing is ordered, even on a break (member: %s)',
		(memberOnly) => {
			const menuImageMap = new Map([['coffee', '/images/menu_default.svg']])
			const props = { ...(memberOnly ? memberSeat : {}), menuImageMap }
			renderSeat({ menu_code: '', state: 'break' }, props)
			expect(screen.queryByLabelText('menu item')).not.toBeInTheDocument()
		},
	)
})

describe('SeatBox member time', () => {
	test('shows the elapsed ratio with both times', () => {
		renderSeat(
			{},
			{
				...memberSeat,
				hoursElapsed: 1,
				minutesElapsed: 90,
				hoursRemaining: 0,
				minutesRemaining: 30,
				elapsedRatio: 0.75,
			},
		)
		expect(screen.getByText('1h 30m')).toBeInTheDocument()
		expect(screen.getByText('あと30m')).toBeInTheDocument()
		expect(screen.getByTestId('seat-time-progress')).toHaveStyle({
			width: '75%',
		})
	})

	test('shows no remaining time after the seat time has passed', () => {
		renderSeat(
			{},
			{
				...memberSeat,
				minutesElapsed: 60,
				hoursRemaining: -1,
				minutesRemaining: -1,
				elapsedRatio: 1,
			},
		)
		expect(screen.getByText('あと0m')).toBeInTheDocument()
		expect(screen.getByTestId('seat-time-progress')).toHaveStyle({
			width: '100%',
		})
	})
})

describe('SeatBox SeatAppearance V2 contract', () => {
	test('shows stars from num_stars on a member seat', () => {
		const baseSeat = createBaseSeat()
		render(
			<SeatBox
				{...createBaseProps({
					memberOnly: true,
					processingSeat: {
						...baseSeat,
						appearance: {
							...baseSeat.appearance,
							top_bar_color: '#123456',
							num_stars: 3,
						},
					},
				})}
			/>,
		)
		expect(screen.getByText('★×3')).toBeInTheDocument()
		expect(screen.getByTestId('seat-accent-bar')).toHaveAttribute(
			'data-schema-version',
			'2',
		)
	})

	test.each([
		['general', 'work', false],
		['general', 'break', false],
		['member', 'work', true],
		['member', 'break', true],
	] as const)(
		'keeps the %s seat in use during %s without the colors and stars of an unreadable appearance',
		(_, state, memberOnly) => {
			render(
				<SeatBox
					{...createBaseProps({
						memberOnly,
						menuImageMap: new Map([['coffee', '/images/coffee.svg']]),
						processingSeat: {
							...createBaseSeat(),
							appearance: null,
							work_name: 'work',
							menu_code: 'coffee',
							state,
							user_profile_image_url: '/images/profile.svg',
						},
					})}
				/>,
			)

			expect(screen.getByTestId('seat-work-name')).toHaveTextContent('work')
			expect(screen.getByText('ユーザー名')).toBeInTheDocument()
			expect(screen.getByRole('img', { name: 'menu item' })).toBeInTheDocument()
			expect(screen.queryAllByLabelText('休憩中')).toHaveLength(
				state === 'break' ? 1 : 0,
			)
			expect(screen.queryAllByText('あと10m')).toHaveLength(memberOnly ? 1 : 0)
			expect(
				screen.queryAllByRole('img', { name: 'profile image' }),
			).toHaveLength(memberOnly ? 1 : 0)

			const seatNumber = screen.getByText('123')
			expect(seatNumber).toBeInTheDocument()
			expect(seatNumber.parentElement?.style.backgroundColor).toBe('')
			expect(screen.queryByTestId('seat-accent-bar')).not.toBeInTheDocument()
			expect(screen.queryByText(/★/)).not.toBeInTheDocument()
		},
	)

	test('shows no stars below 1000 hours', () => {
		renderSeat({ appearance: { num_stars: 0 } })
		expect(screen.queryByText(/^★×/)).not.toBeInTheDocument()
	})

	// ランク機能の終了前に保存された席は rank・rank-visible を持つが、読み込み側が落とすので描画には届かない。
	// 届いたとしても、王冠（ランクの札）は描かない。
	test.each([false, true])(
		'never draws a rank badge, even if the seat data still carries rank fields (member: %s)',
		(memberOnly) => {
			const baseSeat = createBaseSeat()
			const legacyAppearance = {
				...baseSeat.appearance,
				num_stars: 2,
				rank: 10,
				rank_visible: true,
			}
			render(
				<SeatBox
					{...createBaseProps({
						memberOnly,
						processingSeat: { ...baseSeat, appearance: legacyAppearance },
					})}
				/>,
			)
			expect(screen.queryByLabelText(/^ランク/)).not.toBeInTheDocument()
			expect(screen.queryByText(/^R\d+$/)).not.toBeInTheDocument()
			expect(screen.getByText('★×2')).toBeInTheDocument()
		},
	)

	test('uses top-bar-color for the accent bar', () => {
		const baseSeat = createBaseSeat()
		render(
			<SeatBox
				{...createBaseProps({
					processingSeat: {
						...baseSeat,
						appearance: { ...baseSeat.appearance, top_bar_color: '#123456' },
					},
				})}
			/>,
		)
		expect(screen.getByTestId('seat-accent-bar')).toHaveStyle({
			backgroundColor: '#123456',
		})
	})
})
