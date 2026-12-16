import { act, render, screen } from '@testing-library/react'
import { Timestamp } from 'firebase/firestore'
import type { MonitorFirestoreData } from '../hooks/use-monitor-firestore-data'
import { numSeatsOfRoomLayouts } from '../lib/common'
import { Constants } from '../lib/constants'
import { getAllRooms } from '../rooms/rooms-config'
import type { Seat } from '../types/api'
import Seats from './MainContent'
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

	const pagesData = (memberSeats: Seat[] = []) => {
		const data = monitorData({
			ranking: [],
			ranked_at: Timestamp.fromMillis(1),
		})
		data.memberSeats = memberSeats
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
	const advanceOnePage = () =>
		advanceMilliseconds(Constants.pagingIntervalSeconds * 1000)
	const emptyMemberRoomMsec =
		Constants.emptyMemberRoomPagingIntervalSeconds * 1000
	const seatedMember = (seatId: number): Seat => ({
		seat_id: seatId,
		user_id: `user-${seatId}`,
		user_display_name: `member-${seatId}`,
		work_name: '',
		entered_at: Timestamp.fromMillis(1),
		until: Timestamp.fromMillis(2),
		appearance: {
			schema_version: 1,
			top_bar_color: '#000000',
			rank: 0,
			rank_visible: false,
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

	test('pages automatically through general and member rooms when the query page is not an integer', () => {
		routerQuery.page = '1.5'
		renderPages()

		expect(displayedPages()).toEqual([1])
		for (const expectedPage of [2, 3, 1]) {
			advanceOnePage()
			expect(displayedPages()).toEqual([expectedPage])
		}
	})

	test('stays on the room named by an integer query page', () => {
		routerQuery.page = '3'
		renderPages()
		advanceOnePage()

		expect(displayedPages()).toEqual([3])
	})

	test('shows a general room and an occupied member room for the normal interval', () => {
		render(<Seats data={pagesData([seatedMember(1)])} onReadError={vi.fn()} />)

		advanceMilliseconds(Constants.pagingIntervalSeconds * 1000 - 1)
		expect(displayedPages()).toEqual([1])
		advanceMilliseconds(1)
		expect(displayedPages()).toEqual([2])
		advanceOnePage()
		expect(displayedPages()).toEqual([3])
		advanceMilliseconds(Constants.pagingIntervalSeconds * 1000 - 1)
		expect(displayedPages()).toEqual([3])
		advanceMilliseconds(1)
		expect(displayedPages()).toEqual([1])
	})

	test('shows an empty member room for the shorter interval without skipping it', () => {
		renderPages()
		advanceOnePage()
		advanceOnePage()
		expect(displayedPages()).toEqual([3])

		advanceMilliseconds(emptyMemberRoomMsec - 1)
		expect(displayedPages()).toEqual([3])
		advanceMilliseconds(1)
		expect(displayedPages()).toEqual([1])
	})

	test('keeps the interval decided when the page appeared if a member sits down meanwhile', () => {
		const { rerender } = render(
			<Seats data={pagesData()} onReadError={vi.fn()} />,
		)
		advanceOnePage()
		advanceOnePage()
		advanceMilliseconds(emptyMemberRoomMsec - 1)
		rerender(
			<Seats data={pagesData([seatedMember(1)])} onReadError={vi.fn()} />,
		)
		expect(displayedPages()).toEqual([3])
		advanceMilliseconds(1)
		expect(displayedPages()).toEqual([1])
	})

	test('keeps the switch time through repeated seat updates', () => {
		const { rerender } = render(
			<Seats data={pagesData()} onReadError={vi.fn()} />,
		)
		advanceOnePage()
		advanceOnePage()
		for (let i = 0; i < 4; i++) {
			advanceMilliseconds(1000)
			rerender(<Seats data={pagesData()} onReadError={vi.fn()} />)
		}
		expect(displayedPages()).toEqual([3])
		advanceMilliseconds(1000)
		expect(displayedPages()).toEqual([1])
	})

	test('uses the normal interval for a member room that was occupied when it appeared, even if everyone leaves', () => {
		const { rerender } = render(
			<Seats data={pagesData([seatedMember(1)])} onReadError={vi.fn()} />,
		)
		advanceOnePage()
		advanceOnePage()
		advanceMilliseconds(emptyMemberRoomMsec)
		rerender(<Seats data={pagesData()} onReadError={vi.fn()} />)
		expect(displayedPages()).toEqual([3])
		advanceMilliseconds(
			Constants.pagingIntervalSeconds * 1000 - emptyMemberRoomMsec,
		)
		expect(displayedPages()).toEqual([1])
	})

	test('applies the interval of the new page when the number of pages changes', () => {
		const { rerender } = render(
			<Seats data={pagesData()} onReadError={vi.fn()} />,
		)
		advanceOnePage()
		advanceOnePage()
		const shrunk = pagesData()
		if (shrunk.constants) {
			shrunk.constants.youtube_membership_enabled = false
		}
		rerender(<Seats data={shrunk} onReadError={vi.fn()} />)
		// メンバー部屋がなくなり、表示は一般の1ページ目に戻って通常の時間で切り替わる。
		expect(displayedPages()).toEqual([1])
		advanceMilliseconds(Constants.pagingIntervalSeconds * 1000 - 1)
		expect(displayedPages()).toEqual([1])
		advanceMilliseconds(1)
		expect(displayedPages()).toEqual([2])
	})

	/** 臨時の部屋を加えた席数を指定する。DEV の基本の部屋は一般2部屋・メンバー1部屋。 */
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
		advanceOnePage()
		advanceOnePage()
		advanceMilliseconds(emptyMemberRoomMsec - 1)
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
		advanceOnePage()
		advanceOnePage()
		expect(displayedPages()).toEqual([3])
		advanceMilliseconds(emptyMemberRoomMsec - 1)
		// 3ページ目がメンバー部屋から臨時の一般部屋に入れ替わる。
		rerender(
			<Seats
				data={pagesDataWithTemporaryRoom('general')}
				onReadError={vi.fn()}
			/>,
		)
		advanceMilliseconds(Constants.pagingIntervalSeconds * 1000 - 1)
		expect(displayedPages()).toEqual([3])
		advanceMilliseconds(1)
		expect(displayedPages()).toEqual([4])
	})

	test('stays on the room named by the query page even when it is an empty member room', () => {
		routerQuery.page = '3'
		renderPages()
		advanceMilliseconds(Constants.pagingIntervalSeconds * 1000 * 3)

		expect(displayedPages()).toEqual([3])
	})
})
