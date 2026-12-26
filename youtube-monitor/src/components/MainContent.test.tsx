import { act, render, screen } from '@testing-library/react'
import { Timestamp } from 'firebase/firestore'
import type { MonitorFirestoreData } from '../hooks/use-monitor-firestore-data'
import { numSeatsOfRoomLayouts } from '../lib/common'
import { Constants } from '../lib/constants'
import { getAllRooms } from '../rooms/rooms-config'
import type { Seat } from '../types/api'
import Seats from './MainContent'
import { RENDER_RETRY_MAX_DELAY_MS } from './RecoveringErrorBoundary'
import type RoomPages from './RoomPages'

const roomPagesMock = vi.hoisted(() =>
	vi.fn<(props: Parameters<typeof RoomPages>[0]) => void>(),
)
vi.mock('./RoomPages', async (importOriginal) => {
	const { default: ActualRoomPages } =
		await importOriginal<typeof import('./RoomPages')>()
	return {
		default: (props: Parameters<typeof RoomPages>[0]) => {
			roomPagesMock(props)
			return <ActualRoomPages {...props} />
		},
	}
})

// ページ送りを確かめる部屋の並び。一般2部屋・メンバー1部屋に固定し、DEV に部屋を足しても結果を変えない。
vi.mock('../rooms/rooms-config', async (importOriginal) => {
	const original =
		await importOriginal<typeof import('../rooms/rooms-config')>()
	const rooms = original.resolveRoomConfig({
		generalBasicRooms: ['cafeWinterNight', 'christmasTrain'],
		generalTemporaryRooms: ['cafeWinterNight', 'christmasTrain'],
		memberBasicRooms: ['bookOffice'],
		memberTemporaryRooms: ['bookOffice', 'bookOffice2'],
	})
	return { ...original, getAllRooms: () => rooms }
})

const routerQuery = vi.hoisted((): { page?: string } => ({}))

vi.mock('next/router', () => ({
	useRouter: () => ({ query: routerQuery }),
}))
vi.mock('next-i18next/pages', async () =>
	(await import('../dev/test-translation')).mockTranslationModule(),
)
vi.mock('next/font/google', () => ({
	M_PLUS_Rounded_1c: () => ({ style: { fontFamily: 'mock-font' } }),
	Source_Code_Pro: () => ({ style: { fontFamily: 'mock-code-font' } }),
}))

const monitorData = (
	workNameTrend: MonitorFirestoreData['workNameTrend'],
): MonitorFirestoreData => ({
	menuItems: [],
	seatControlSync: { isCurrent: true },
	generalSeats: [],
	memberSeats: [],
	constants: {
		max_seats: 10,
		member_max_seats: 5,
		min_vacancy_rate: 0.2,
		youtube_membership_enabled: false,
		fixed_max_seats_enabled: true,
	},
	workNameTrend,
})

describe('MainContent work-name-trend display', () => {
	beforeEach(() => {
		vi.stubEnv('NEXT_PUBLIC_ROOM_CONFIG', 'DEV')
		vi.stubEnv('NEXT_PUBLIC_API_ENDPOINT', 'http://localhost:3000')
		vi.stubEnv('NEXT_PUBLIC_API_KEY', 'ci-dummy-api-key')
		vi.stubGlobal(
			'fetch',
			vi.fn().mockResolvedValue({ ok: true, json: async () => ({}) }),
		)
		vi.spyOn(console, 'log').mockImplementation(() => undefined)
	})

	afterEach(() => {
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
		vi.unstubAllEnvs()
	})

	test('shows safe waiting text for an empty trend', () => {
		render(
			<Seats
				data={monitorData({ ranking: [], ranked_at: Timestamp.fromMillis(1) })}
				onReadError={vi.fn()}
			/>,
		)

		expect(screen.getByTestId('trend-content').textContent).toBe('集計中です')
	})

	test('renders valid trend data passed to the component', () => {
		// 作業例の行が実際に幅を持つものとして測らせる。
		vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
			width: 541,
		} as DOMRect)
		render(
			<Seats
				data={monitorData({
					ranking: [{ rank: 1, genre: '語学', count: 9, examples: ['英単語'] }],
					ranked_at: Timestamp.fromMillis(1),
				})}
				onReadError={vi.fn()}
			/>,
		)

		expect(screen.getByTestId('trend-content').textContent).toBe(
			'語学9人英単語',
		)
	})
})

describe('MainContent paging', () => {
	beforeEach(() => {
		vi.useFakeTimers()
		vi.stubEnv('NEXT_PUBLIC_ROOM_CONFIG', 'DEV')
		vi.stubEnv('NEXT_PUBLIC_API_KEY', 'ci-dummy-api-key')
		vi.stubGlobal(
			'fetch',
			vi.fn().mockResolvedValue({ ok: true, json: async () => ({}) }),
		)
		vi.spyOn(console, 'log').mockImplementation(() => undefined)
	})

	afterEach(() => {
		delete routerQuery.page
		vi.useRealTimers()
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
		vi.unstubAllEnvs()
	})

	const pagesData = (memberSeats: Seat[] = [], generalSeats: Seat[] = []) => {
		const data = monitorData({
			ranking: [],
			ranked_at: Timestamp.fromMillis(1),
		})
		data.memberSeats = memberSeats
		data.generalSeats = generalSeats
		if (data.constants) {
			data.constants.youtube_membership_enabled = true
		}
		return data
	}
	const renderPages = () => {
		render(<Seats data={pagesData()} onReadError={vi.fn()} />)
	}
	const advanceMilliseconds = (milliseconds: number) =>
		act(() => {
			vi.advanceTimersByTime(milliseconds)
		})
	const occupiedRoomMsec = Constants.pagingIntervalSeconds * 1000
	const emptyRoomMsec = Constants.emptyRoomPagingIntervalSeconds * 1000
	const passEmptyRoom = () => advanceMilliseconds(emptyRoomMsec)
	const passOccupiedRoom = () => advanceMilliseconds(occupiedRoomMsec)
	const seatedUser = (seatId: number): Seat => ({
		seat_id: seatId,
		user_id: `user-${seatId}`,
		user_display_name: `member-${seatId}`,
		work_name: '',
		entered_at: Timestamp.fromMillis(1),
		until: Timestamp.fromMillis(2),
		appearance: {
			schema_version: 1,
			top_bar_color: '#000000',
			num_stars: 0,
		},
		menu_code: '',
		state: 'work',
		current_state_started_at: Timestamp.fromMillis(1),
		current_state_until: Timestamp.fromMillis(2),
		cumulative_work_sec: 0,
		daily_cumulative_work_sec: 0,
		user_profile_image_url: '',
	})
	/** 表示中のページ番号。一般席のページ、メンバー席のページの順に並ぶ。 */
	const displayedPages = () =>
		roomPagesMock.mock.lastCall?.[0].pages.flatMap((page, index) =>
			page.display ? [index + 1] : [],
		)

	test('keeps paging through the other rooms while one seat cannot be rendered', () => {
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
		const brokenSeat = {
			...seatedUser(1),
			entered_at: undefined,
		} as unknown as Seat
		const { rerender } = render(
			<Seats data={pagesData([], [brokenSeat])} onReadError={vi.fn()} />,
		)
		// 表示できない1番目の部屋だけが抜け、ほかの部屋へは予定どおり切り替わる。
		expect(screen.queryByText('!1')).not.toBeInTheDocument()
		passOccupiedRoom()
		expect(displayedPages()).toEqual([2])
		passEmptyRoom()
		expect(displayedPages()).toEqual([3])
		expect(screen.getByText('/1')).toBeVisible()

		rerender(<Seats data={pagesData()} onReadError={vi.fn()} />)
		advanceMilliseconds(RENDER_RETRY_MAX_DELAY_MS)
		expect(screen.getByText('!1')).toBeInTheDocument()
	})

	test('pages automatically through general and member rooms when the query page is not an integer', () => {
		routerQuery.page = '1.5'
		renderPages()

		expect(displayedPages()).toEqual([1])
		for (const expectedPage of [2, 3, 1]) {
			passEmptyRoom()
			expect(displayedPages()).toEqual([expectedPage])
		}
	})

	test('stays on the room named by an integer query page', () => {
		routerQuery.page = '3'
		renderPages()
		passEmptyRoom()

		expect(displayedPages()).toEqual([3])
	})

	test('shows occupied general and member rooms for the normal interval', () => {
		const secondRoomFirstSeatId =
			numSeatsOfRoomLayouts(getAllRooms().generalBasicRooms.slice(0, 1)) + 1
		render(
			<Seats
				data={pagesData(
					[seatedUser(1)],
					[seatedUser(1), seatedUser(secondRoomFirstSeatId)],
				)}
				onReadError={vi.fn()}
			/>,
		)

		for (const [page, nextPage] of [
			[1, 2],
			[2, 3],
			[3, 1],
		]) {
			advanceMilliseconds(occupiedRoomMsec - 1)
			expect(displayedPages()).toEqual([page])
			advanceMilliseconds(1)
			expect(displayedPages()).toEqual([nextPage])
		}
	})

	test('shows empty general and member rooms for the shorter interval without skipping them', () => {
		renderPages()

		for (const [page, nextPage] of [
			[1, 2],
			[2, 3],
			[3, 1],
		]) {
			advanceMilliseconds(emptyRoomMsec - 1)
			expect(displayedPages()).toEqual([page])
			advanceMilliseconds(1)
			expect(displayedPages()).toEqual([nextPage])
		}
	})

	test('decides the interval for each room separately', () => {
		render(
			<Seats data={pagesData([], [seatedUser(1)])} onReadError={vi.fn()} />,
		)

		passOccupiedRoom()
		expect(displayedPages()).toEqual([2])
		passEmptyRoom()
		expect(displayedPages()).toEqual([3])
		passEmptyRoom()
		expect(displayedPages()).toEqual([1])
	})

	test('keeps the interval decided when the page appeared if someone sits down meanwhile', () => {
		const { rerender } = render(
			<Seats data={pagesData()} onReadError={vi.fn()} />,
		)
		passEmptyRoom()
		passEmptyRoom()
		advanceMilliseconds(emptyRoomMsec - 1)
		rerender(<Seats data={pagesData([seatedUser(1)])} onReadError={vi.fn()} />)
		expect(displayedPages()).toEqual([3])
		advanceMilliseconds(1)
		expect(displayedPages()).toEqual([1])
	})

	test('keeps the switch time through repeated seat updates', () => {
		const { rerender } = render(
			<Seats data={pagesData()} onReadError={vi.fn()} />,
		)
		passEmptyRoom()
		passEmptyRoom()
		for (let i = 0; i < 4; i++) {
			advanceMilliseconds(1000)
			rerender(<Seats data={pagesData()} onReadError={vi.fn()} />)
		}
		expect(displayedPages()).toEqual([3])
		advanceMilliseconds(1000)
		expect(displayedPages()).toEqual([1])
	})

	test('uses the normal interval for a room that was occupied when it appeared, even if everyone leaves', () => {
		const { rerender } = render(
			<Seats data={pagesData([seatedUser(1)])} onReadError={vi.fn()} />,
		)
		passEmptyRoom()
		passEmptyRoom()
		advanceMilliseconds(emptyRoomMsec)
		rerender(<Seats data={pagesData()} onReadError={vi.fn()} />)
		expect(displayedPages()).toEqual([3])
		advanceMilliseconds(occupiedRoomMsec - emptyRoomMsec)
		expect(displayedPages()).toEqual([1])
	})

	test('applies the interval of the new page when the number of pages changes', () => {
		const { rerender } = render(
			<Seats data={pagesData([], [seatedUser(1)])} onReadError={vi.fn()} />,
		)
		passOccupiedRoom()
		passEmptyRoom()
		const shrunk = pagesData([], [seatedUser(1)])
		if (shrunk.constants) {
			shrunk.constants.youtube_membership_enabled = false
		}
		rerender(<Seats data={shrunk} onReadError={vi.fn()} />)
		// メンバー部屋がなくなり、表示は人がいる一般の1ページ目に戻って通常の時間で切り替わる。
		expect(displayedPages()).toEqual([1])
		advanceMilliseconds(occupiedRoomMsec - 1)
		expect(displayedPages()).toEqual([1])
		advanceMilliseconds(1)
		expect(displayedPages()).toEqual([2])
	})

	/** 臨時の部屋を加えた席数を指定する。基本の部屋は一般2部屋・メンバー1部屋。 */
	const pagesDataWithTemporaryRoom = (kind: 'general' | 'member') => {
		const data = pagesData()
		if (data.constants) {
			const rooms = getAllRooms()
			data.constants.fixed_max_seats_enabled = false
			data.constants.max_seats =
				numSeatsOfRoomLayouts(rooms.generalBasicRooms) +
				(kind === 'general' ? 1 : 0)
			data.constants.member_max_seats =
				numSeatsOfRoomLayouts(rooms.memberBasicRooms) +
				(kind === 'member' ? 1 : 0)
		}
		return data
	}

	test('keeps the switch time of the displayed room when a room is added behind it', () => {
		const { rerender } = render(
			<Seats data={pagesData()} onReadError={vi.fn()} />,
		)
		passEmptyRoom()
		passEmptyRoom()
		advanceMilliseconds(emptyRoomMsec - 1)
		rerender(
			<Seats
				data={pagesDataWithTemporaryRoom('member')}
				onReadError={vi.fn()}
			/>,
		)
		expect(displayedPages()).toEqual([3])
		advanceMilliseconds(1)
		expect(displayedPages()).toEqual([4])
	})

	test('shows a replaced room for its own interval when the number of pages stays the same', () => {
		const { rerender } = render(
			<Seats
				data={pagesDataWithTemporaryRoom('member')}
				onReadError={vi.fn()}
			/>,
		)
		passEmptyRoom()
		passEmptyRoom()
		expect(displayedPages()).toEqual([3])
		advanceMilliseconds(emptyRoomMsec - 1)
		// 3ページ目が無人のメンバー部屋から、人がいる臨時の一般部屋に入れ替わる。
		const replaced = pagesDataWithTemporaryRoom('general')
		replaced.generalSeats = [
			seatedUser(numSeatsOfRoomLayouts(getAllRooms().generalBasicRooms) + 1),
		]
		rerender(<Seats data={replaced} onReadError={vi.fn()} />)
		advanceMilliseconds(occupiedRoomMsec - 1)
		expect(displayedPages()).toEqual([3])
		advanceMilliseconds(1)
		expect(displayedPages()).toEqual([4])
	})

	test('stays on the room named by the query page even when it is an empty room', () => {
		routerQuery.page = '3'
		renderPages()
		advanceMilliseconds(occupiedRoomMsec * 3)

		expect(displayedPages()).toEqual([3])
	})

	test('advances member seat elapsed and remaining time while pinned to a single room via query page', () => {
		const minute = 60_000
		const now = Date.UTC(2026, 0, 1, 10, 0, 0)
		vi.setSystemTime(now)
		routerQuery.page = '3'

		const memberSeat: Seat = {
			...seatedUser(1),
			entered_at: Timestamp.fromMillis(now - 65 * minute),
			until: Timestamp.fromMillis(now + 30 * minute),
		}
		render(<Seats data={pagesData([memberSeat])} onReadError={vi.fn()} />)

		expect(displayedPages()).toEqual([3])
		expect(screen.getByText('1h 5m')).toBeVisible()
		expect(screen.getByText('あと30m')).toBeVisible()

		advanceMilliseconds(3 * minute)

		expect(screen.getByText('1h 8m')).toBeVisible()
		expect(screen.getByText('あと27m')).toBeVisible()
	})

	test.each([
		['部屋を順に切り替える表示', undefined],
		['一般の部屋に固定した表示', '1'],
	])('does not add a minute timer: %s', (_name, page) => {
		const setIntervalSpy = vi.spyOn(globalThis, 'setInterval')
		routerQuery.page = page
		render(
			<Seats
				data={pagesData([seatedUser(1)], [seatedUser(1)])}
				onReadError={vi.fn()}
			/>,
		)
		advanceMilliseconds(60_000)

		expect(
			setIntervalSpy.mock.calls.filter(([, delay]) => delay === 60_000),
		).toEqual([])
	})
})
