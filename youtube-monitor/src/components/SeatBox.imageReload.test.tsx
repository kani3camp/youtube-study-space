import { fireEvent, render, screen } from '@testing-library/react'
import type { Timestamp } from 'firebase/firestore'
import type { ComponentPropsWithoutRef } from 'react'
import type { Seat } from '../types/api'
import SeatBox, { MAX_IMAGE_RELOAD_ATTEMPTS, type SeatProps } from './SeatBox'

vi.mock('next-i18next/pages', async () =>
	(await import('../dev/test-translation')).mockTranslationModule(),
)

vi.mock('next/image', () => ({
	__esModule: true,
	default: ({ alt, src, onError, onLoad }: ComponentPropsWithoutRef<'img'>) => (
		// biome-ignore lint/performance/noImgElement: next/image の代替としてテスト内で描画する
		<img
			alt={alt}
			src={src}
			srcSet="/optimized 1x"
			onError={onError}
			onLoad={onLoad}
		/>
	),
}))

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

describe('SeatBox profile image', () => {
	const timestamp = {} as Timestamp
	const occupiedSeat: Seat = {
		seat_id: 1,
		user_id: 'user1',
		user_display_name: 'ユーザー名',
		work_name: '',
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
		user_profile_image_url: 'https://example.com/a.png',
	}
	const seatProps = (seat: Seat | undefined): SeatProps => ({
		globalSeatId: 1,
		isUsed: seat !== undefined,
		memberOnly: true,
		hoursRemaining: 0,
		minutesRemaining: 10,
		hoursElapsed: 0,
		minutesElapsed: 3,
		elapsedRatio: 0,

		processingSeat: seat,
		seatPosition: { x: 0, y: 0, rotate: 0 },
		seatShape: { widthPx: 230, heightPx: 150 },
		menuImageMap: new Map(),
	})

	test('immediately retries a failing image without srcset up to the cap', () => {
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
		render(<SeatBox {...seatProps(occupiedSeat)} />)
		const image = screen.getByAltText('profile image')
		const srcs = new Set<string | null>()
		for (let i = 0; i < MAX_IMAGE_RELOAD_ATTEMPTS; i++) {
			fireEvent.error(image)
			expect(image.getAttribute('src')).toMatch(
				/^https:\/\/example\.com\/a\.png\?\d+$/,
			)
			expect(image).not.toHaveAttribute('srcset')
			srcs.add(image.getAttribute('src'))
		}
		expect(srcs.size).toBe(MAX_IMAGE_RELOAD_ATTEMPTS)

		const lastSrc = image.getAttribute('src')
		fireEvent.error(image)
		expect(image).toHaveAttribute('src', lastSrc)
	})

	test('another user with the same image URL gets a fresh set of retries', () => {
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
		const { rerender } = render(<SeatBox {...seatProps(occupiedSeat)} />)
		for (let i = 0; i <= MAX_IMAGE_RELOAD_ATTEMPTS; i++) {
			fireEvent.error(screen.getByAltText('profile image'))
		}

		rerender(<SeatBox {...seatProps({ ...occupiedSeat, user_id: 'user2' })} />)
		expect(screen.getByAltText('profile image')).toHaveAttribute(
			'src',
			'https://example.com/a.png',
		)
	})

	test('re-entering the same seat gets a fresh set of retries', () => {
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
		const { rerender } = render(<SeatBox {...seatProps(occupiedSeat)} />)
		for (let i = 0; i <= MAX_IMAGE_RELOAD_ATTEMPTS; i++) {
			fireEvent.error(screen.getByAltText('profile image'))
		}

		rerender(<SeatBox {...seatProps(undefined)} />)
		rerender(<SeatBox {...seatProps(occupiedSeat)} />)
		const image = screen.getByAltText('profile image')
		expect(image).toHaveAttribute('src', 'https://example.com/a.png')

		fireEvent.error(image)
		expect(image.getAttribute('src')).toMatch(/a\.png\?\d+$/)
	})
})

describe('SeatBox ordered menu image', () => {
	const timestamp = {} as Timestamp
	const seat = (overrides: Partial<Seat> = {}): Seat => ({
		seat_id: 1,
		user_id: 'user1',
		user_display_name: 'ユーザー名',
		work_name: '',
		entered_at: timestamp,
		until: timestamp,
		appearance: {
			schema_version: 2,
			top_bar_color: '#5BD27D',
			num_stars: 0,
		},
		menu_code: 'coffee',
		state: 'work',
		current_state_started_at: timestamp,
		current_state_until: timestamp,
		cumulative_work_sec: 0,
		daily_cumulative_work_sec: 0,
		user_profile_image_url: '',
		...overrides,
	})
	const props = (
		processingSeat: Seat | undefined,
		menuImageMap = new Map([['coffee', '/images/menu/coffee.svg']]),
	): SeatProps => ({
		globalSeatId: 1,
		isUsed: processingSeat !== undefined,
		memberOnly: false,
		hoursRemaining: 0,
		minutesRemaining: 10,
		hoursElapsed: 0,
		minutesElapsed: 3,
		elapsedRatio: 0,
		processingSeat,
		seatPosition: { x: 0, y: 0, rotate: 0 },
		seatShape: { widthPx: 140, heightPx: 100 },
		menuImageMap,
	})
	const nameFontSize = () =>
		screen.getByText('ユーザー名').parentElement?.style.fontSize

	test('drops a broken image and gives the name its width back, on a work seat and on a break', () => {
		const withoutOrder = render(<SeatBox {...props(seat({ menu_code: '' }))} />)
		const widthWithoutImage = nameFontSize()
		withoutOrder.unmount()

		const { rerender } = render(<SeatBox {...props(seat())} />)
		expect(nameFontSize()).not.toBe(widthWithoutImage)
		fireEvent.error(screen.getByAltText('menu item'))
		expect(screen.queryByAltText('menu item')).not.toBeInTheDocument()
		expect(nameFontSize()).toBe(widthWithoutImage)

		// 同じ席が休憩に入り、作業に戻っても、読み込めなかった絵は戻らない。
		rerender(<SeatBox {...props(seat({ state: 'break' }))} />)
		expect(screen.queryByAltText('menu item')).not.toBeInTheDocument()
		rerender(<SeatBox {...props(seat({ state: 'work' }))} />)
		expect(screen.queryByAltText('menu item')).not.toBeInTheDocument()
		expect(nameFontSize()).toBe(widthWithoutImage)
	})

	test('a break shows a working image like a work seat does', () => {
		render(<SeatBox {...props(seat({ state: 'break' }))} />)
		expect(screen.getByAltText('menu item')).toHaveAttribute(
			'src',
			'/images/menu/coffee.svg',
		)
	})

	test('shows the image again when its URL changes', () => {
		const { rerender } = render(<SeatBox {...props(seat())} />)
		fireEvent.error(screen.getByAltText('menu item'))
		expect(screen.queryByAltText('menu item')).not.toBeInTheDocument()

		rerender(
			<SeatBox
				{...props(seat(), new Map([['coffee', '/images/menu/coffee-v2.svg']]))}
			/>,
		)
		expect(screen.getByAltText('menu item')).toHaveAttribute(
			'src',
			'/images/menu/coffee-v2.svg',
		)
	})

	test('another user, or the same user entering again, gets the image again', () => {
		const { rerender } = render(<SeatBox {...props(seat())} />)
		fireEvent.error(screen.getByAltText('menu item'))

		rerender(<SeatBox {...props(seat({ user_id: 'user2' }))} />)
		expect(screen.getByAltText('menu item')).toBeInTheDocument()

		fireEvent.error(screen.getByAltText('menu item'))
		rerender(<SeatBox {...props(undefined)} />)
		rerender(<SeatBox {...props(seat({ user_id: 'user2' }))} />)
		expect(screen.getByAltText('menu item')).toBeInTheDocument()
	})

	test('the same user entering again without a vacant render gets the image again', () => {
		const enteredAt = (seconds: number) => ({ seconds }) as Timestamp
		const { rerender } = render(
			<SeatBox {...props(seat({ entered_at: enteredAt(100) }))} />,
		)
		fireEvent.error(screen.getByAltText('menu item'))
		rerender(<SeatBox {...props(seat({ entered_at: enteredAt(200) }))} />)
		expect(screen.getByAltText('menu item')).toBeInTheDocument()
	})

	test('a failure is forgotten once another user or another URL was shown', () => {
		const { rerender } = render(<SeatBox {...props(seat())} />)
		fireEvent.error(screen.getByAltText('menu item'))
		rerender(<SeatBox {...props(seat({ user_id: 'user2' }))} />)
		rerender(<SeatBox {...props(seat())} />)
		expect(screen.getByAltText('menu item')).toBeInTheDocument()

		fireEvent.error(screen.getByAltText('menu item'))
		const otherImage = new Map([['coffee', '/images/menu/coffee-v2.svg']])
		rerender(<SeatBox {...props(seat(), otherImage)} />)
		rerender(<SeatBox {...props(seat())} />)
		expect(screen.getByAltText('menu item')).toHaveAttribute(
			'src',
			'/images/menu/coffee.svg',
		)
	})
})
