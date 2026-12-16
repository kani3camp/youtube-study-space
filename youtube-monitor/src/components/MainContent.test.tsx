import { act, render, screen } from '@testing-library/react'
import { Timestamp } from 'firebase/firestore'
import type { MonitorFirestoreData } from '../hooks/use-monitor-firestore-data'
import { Constants } from '../lib/constants'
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

	const renderPages = () => {
		const data = monitorData({
			ranking: [],
			ranked_at: Timestamp.fromMillis(1),
		})
		if (data.constants) {
			data.constants.youtube_membership_enabled = true
		}
		render(<Seats data={data} onReadError={vi.fn()} />)
	}
	const advanceOnePage = () =>
		act(() => {
			vi.advanceTimersByTime(Constants.pagingIntervalSeconds * 1000)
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
})
