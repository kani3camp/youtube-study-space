import { act, fireEvent, render, screen } from '@testing-library/react'
import { Timestamp } from 'firebase/firestore'
import type { ReactElement } from 'react'
import {
	MAX_EXTERNAL_IMAGE_RETRY_DELAY_MS,
	MAX_LOCAL_IMAGE_RETRY_DELAY_MS,
} from '../lib/image-retry'
import type { Seat } from '../types/api'
import type { RoomLayout } from '../types/room-layout'
import BackgroundImage from './BackgroundImage'
import MenuBox from './MenuBox'
import SeatBox, { MAX_IMAGE_RELOAD_ATTEMPTS } from './SeatBox'
import SeatsPage from './SeatsPage'

vi.mock('next-i18next/pages', async () =>
	(await import('../dev/test-translation')).mockTranslationModule(),
)

vi.mock('next/font/google', () => ({
	M_PLUS_Rounded_1c: () => ({ style: { fontFamily: 'rounded' } }),
	Source_Code_Pro: () => ({ style: { fontFamily: 'code' } }),
}))

const FIRST_DELAY_MS = 5_000
const HOUR_MS = 60 * 60_000

const seat = (overrides: Partial<Seat> = {}): Seat => ({
	seat_id: 1,
	user_id: 'user1',
	user_display_name: 'ユーザー名',
	work_name: '',
	entered_at: Timestamp.fromMillis(0),
	until: Timestamp.fromMillis(HOUR_MS),
	appearance: { schema_version: 2, top_bar_color: '#5BD27D', num_stars: 0 },
	menu_code: '',
	state: 'work',
	current_state_started_at: Timestamp.fromMillis(0),
	current_state_until: Timestamp.fromMillis(HOUR_MS),
	cumulative_work_sec: 0,
	daily_cumulative_work_sec: 0,
	user_profile_image_url: '',
	...overrides,
})

const seatBox = (
	processingSeat: Seat | undefined,
	menuImage = '/images/menu/coffee.svg',
) => (
	<SeatBox
		globalSeatId={1}
		isUsed={processingSeat !== undefined}
		memberOnly={true}
		hoursRemaining={0}
		minutesRemaining={10}
		hoursElapsed={0}
		minutesElapsed={3}
		elapsedRatio={0}
		processingSeat={processingSeat}
		seatPosition={{ x: 0, y: 0, rotate: 0 }}
		seatShape={{ widthPx: 230, heightPx: 150 }}
		menuImageMap={new Map([['coffee', menuImage]])}
	/>
)
const avatar = (url = 'https://yt3.ggpht.com/a.png') =>
	seatBox(seat({ user_profile_image_url: url }))

const room = (
	floorImage = '/images/rooms/a.png',
	memberOnly = false,
	display = true,
) => {
	const roomLayout: RoomLayout = {
		floor_image: floorImage,
		font_size_ratio: 1,
		room_shape: { width: 1520, height: 1000 },
		seat_shape: { width: 140, height: 100 },
		partition_shapes: [],
		seats: [],
		partitions: [],
	}
	return (
		<SeatsPage
			roomLayout={roomLayout}
			usedSeats={[]}
			firstSeatId={1}
			display={display}
			memberOnly={memberOnly}
			menuImageMap={new Map()}
		/>
	)
}

const menuCard = (imageUrl = '/images/menu/coffee.svg') => (
	<MenuBox
		first={{ item: { code: 'coffee', name: 'コーヒー', image: '' }, imageUrl }}
		firstNumber={1}
		second={null}
		secondNumber={null}
		display={true}
	/>
)

const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
const image = (alt: string) => screen.getByAltText<HTMLImageElement>(alt)
/** すぐに行う読み直しも含めて、いま出している画像を失敗させる。 */
const failAll = (alt: string) => {
	const failing = image(alt)
	let src: string
	do {
		src = failing.src
		fireEvent.error(failing)
	} while (failing.src !== src)
}

describe('images after a temporary outage', () => {
	beforeEach(() => {
		vi.useFakeTimers()
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
	})
	afterEach(() => {
		vi.useRealTimers()
		vi.restoreAllMocks()
	})

	const cases: [string, string, () => ReactElement][] = [
		['avatar', 'profile image', () => avatar()],
		['general room', 'room image', () => room()],
		['member room', 'room image', () => room('/images/rooms/m.png', true)],
		['menu card', 'menu item', () => menuCard()],
		['background', 'background image', () => <BackgroundImage />],
	]

	test.each(cases)(
		'%s is loaded again with growing delays, and then left alone',
		async (_name, alt, ui) => {
			render(ui())
			const healthySrc = image(alt).getAttribute('src')
			const healthySrcSet = image(alt).getAttribute('srcset')
			for (const delay of [FIRST_DELAY_MS, 2 * FIRST_DELAY_MS]) {
				const failed = image(alt)
				failAll(alt)
				await advance(delay - 1)
				expect(image(alt)).toBe(failed)
				await advance(1)
				expect(image(alt)).not.toBe(failed)
				expect(image(alt).getAttribute('src')).toBe(healthySrc)
				expect(image(alt).getAttribute('srcset')).toBe(healthySrcSet)
			}

			const recovered = image(alt)
			fireEvent.load(recovered)
			await advance(24 * HOUR_MS)
			expect(image(alt)).toBe(recovered)
			expect(vi.getTimerCount()).toBe(0)
		},
	)

	test.each(cases)(
		'%s that never loads is retried at a limited rate, without flooding the log',
		async (name, alt, ui) => {
			const maxDelayMs =
				name === 'avatar'
					? MAX_EXTERNAL_IMAGE_RETRY_DELAY_MS
					: MAX_LOCAL_IMAGE_RETRY_DELAY_MS
			render(ui())
			const srcs = new Set<string>()
			let numRounds = 0
			let current: HTMLImageElement | undefined
			const end = Date.now() + 288 * maxDelayMs
			while (Date.now() < end) {
				if (image(alt) !== current) {
					current = image(alt)
					numRounds += 1
					fireEvent.error(current)
					for (let i = 0; i < 5; i++) {
						srcs.add(current.src)
						fireEvent.error(current)
					}
					expect(vi.getTimerCount()).toBeLessThanOrEqual(1)
				}
				await advance(maxDelayMs / 10)
			}
			expect(numRounds).toBeGreaterThan(200)
			expect(numRounds).toBeLessThan(288 + 10)
			expect(srcs.size).toBeLessThan(5)
			expect(vi.mocked(console.error).mock.calls.length).toBeLessThan(6)
		},
	)

	test.each(cases)(
		'%s stops waiting when it is removed',
		async (_name, alt, ui) => {
			const { unmount } = render(ui())
			failAll(alt)
			expect(vi.getTimerCount()).toBe(1)
			unmount()
			expect(vi.getTimerCount()).toBe(0)
		},
	)

	test.each<[string, string, ReactElement, ReactElement]>([
		['room', 'room image', room(), room('/images/rooms/b.png')],
		['menu card', 'menu item', menuCard(), menuCard('/images/menu/b.svg')],
		['avatar', 'profile image', avatar(), avatar('https://yt3.ggpht.com/b')],
	])(
		'%s with a new URL starts over with the first delay',
		async (_name, alt, before, after) => {
			const { rerender } = render(before)
			for (let i = 0; i < 5; i++) {
				failAll(alt)
				await advance(MAX_EXTERNAL_IMAGE_RETRY_DELAY_MS)
			}
			failAll(alt)

			rerender(after)
			expect(vi.getTimerCount()).toBe(0)
			const failed = image(alt)
			failAll(alt)
			await advance(FIRST_DELAY_MS)
			expect(image(alt)).not.toBe(failed)
		},
	)

	test.each<[string, string, ReactElement, ReactElement]>([
		['room', 'room image', room(), room('/images/rooms/b.png')],
		['menu card', 'menu item', menuCard(), menuCard('/images/menu/b.svg')],
	])(
		'%s keeps its element when a working image gets a new URL',
		async (_name, alt, before, after) => {
			const { rerender } = render(before)
			failAll(alt)
			await advance(FIRST_DELAY_MS)
			const recovered = image(alt)
			fireEvent.load(recovered)
			await advance(0)

			rerender(after)
			expect(image(alt)).toBe(recovered)
		},
	)

	test('a hidden room is loaded again before it is shown', async () => {
		const { rerender } = render(room())
		const failed = image('room image')
		failAll('room image')
		rerender(room(undefined, false, false))
		await advance(FIRST_DELAY_MS)
		const recovered = image('room image')
		expect(recovered).not.toBe(failed)
		fireEvent.load(recovered)
		await advance(0)

		rerender(room())
		expect(image('room image')).toBe(recovered)
		expect(vi.getTimerCount()).toBe(0)
	})

	test('a loaded image gets its immediate retries back', async () => {
		render(avatar())
		const element = image('profile image')
		for (let round = 0; round < 2; round++) {
			for (let i = 1; i <= MAX_IMAGE_RELOAD_ATTEMPTS; i++) {
				fireEvent.error(element)
				expect(element.src).toMatch(new RegExp(`\\?${i}$`))
			}
			fireEvent.load(element)
			await advance(0)
		}
		expect(image('profile image')).toBe(element)
		expect(vi.getTimerCount()).toBe(0)
	})

	// 一覧（menu.json）の絵は絶対 URL で、変換を通さずに出す。読み込み直しても同じ URL のままにする。
	test.each<[string, (url: string) => ReactElement]>([
		['menu card', (url) => menuCard(url)],
		['seat', (url) => seatBox(seat({ menu_code: 'coffee' }), url)],
	])(
		'a remote menu image on a %s is retried with the same URL',
		async (_name, ui) => {
			const url = 'https://images.example.com/sample%2Esvg#top'
			const { container } = render(ui(url))
			const current = () => container.querySelector('img')
			for (const delay of [FIRST_DELAY_MS, 2 * FIRST_DELAY_MS]) {
				const failed = current() as HTMLImageElement
				fireEvent.error(failed)
				await advance(delay)
				expect(current()).not.toBe(failed)
				expect(current()).toHaveAttribute('src', url)
				expect(current()).not.toHaveAttribute('srcset')
			}
			fireEvent.load(current() as HTMLImageElement)
			await advance(0)
			expect(image('menu item')).toBeVisible()
			expect(vi.getTimerCount()).toBe(0)
		},
	)

	describe('ordered menu image on a seat', () => {
		const ordered = seat({ menu_code: 'coffee' })
		const shown = () => screen.queryByAltText('menu item')
		const hidden = () => screen.getByRole('presentation', { hidden: true })

		test('stays out of the way until it has loaded again', async () => {
			render(seatBox(ordered))
			fireEvent.error(image('menu item'))
			for (const delay of [FIRST_DELAY_MS, 2 * FIRST_DELAY_MS]) {
				const failed = hidden()
				await advance(delay)
				expect(hidden()).not.toBe(failed)
				expect(hidden()).not.toBeVisible()
				expect(shown()).not.toBeInTheDocument()
				if (delay === FIRST_DELAY_MS) {
					fireEvent.error(hidden())
				}
			}
			const recovered = hidden()
			fireEvent.load(recovered)
			await advance(0)
			expect(shown()).toBe(recovered)
			expect(shown()).toBeVisible()
			expect(vi.getTimerCount()).toBe(0)
		})

		test('stops waiting when the seat becomes vacant', () => {
			const { rerender } = render(seatBox(ordered))
			fireEvent.error(image('menu item'))
			expect(vi.getTimerCount()).toBe(1)
			rerender(seatBox(undefined))
			expect(vi.getTimerCount()).toBe(0)
		})
	})
})
