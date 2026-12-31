import { act, render, screen } from '@testing-library/react'
import { Timestamp } from 'firebase/firestore'
import type { ReactNode } from 'react'
import { MENU_CATALOG_RETRY_MS } from '../hooks/use-menu-catalog'
import type { MonitorFirestoreState } from '../hooks/use-monitor-firestore-data'
import Home, { getServerSideProps, Monitor } from '../pages/index'
import type { Menu, Seat } from '../types/api'
import { RENDER_RETRY_BASE_DELAY_MS } from './RecoveringErrorBoundary'

const firestore = vi.hoisted(() => ({
	data: undefined as unknown as MonitorFirestoreState,
}))
vi.mock('../hooks/use-monitor-firestore-data', () => ({
	useMonitorFirestoreData: () => firestore.data,
}))
vi.mock('next/router', () => ({ useRouter: () => ({ query: {} }) }))
vi.mock('next-i18next/pages', async () =>
	(await import('../dev/test-translation')).mockTranslationModule(),
)
vi.mock('next/font/google', () => ({
	M_PLUS_Rounded_1c: () => ({ style: { fontFamily: 'mock-font' } }),
	Source_Code_Pro: () => ({ style: { fontFamily: 'mock-code-font' } }),
}))
vi.mock('./BackgroundImage', () => ({ default: () => null }))
vi.mock('./BgmPlayer', () => ({ default: () => null }))
const clock = vi.hoisted(() => ({ isBroken: false }))
vi.mock('./Clock', () => ({
	default: () => {
		if (clock.isBroken) {
			throw new Error('broken clock')
		}
		return null
	},
}))
vi.mock('./ColorBar', () => ({ default: () => null }))
vi.mock('./MonitorAuthGate', () => ({
	default: ({ children }: { children: ReactNode }) => children,
}))
vi.mock('./BottomBar', () => ({ default: () => null }))
vi.mock('./Timer', () => ({ default: () => null }))
vi.mock('./Usage', () => ({ default: () => null }))
vi.mock('../hooks/use-time-theme', () => ({
	useTimeTheme: () => ({
		timeTheme: 'day',
		textTone: 'dark',
		contrastBridge: false,
	}),
}))

const ENDED_IMAGE = 'https://images.example.com/ended-soup.svg'
const ONSALE_IMAGE = 'https://images.example.com/sample-tea.svg'

const seat = (menuCode: string): Seat => ({
	seat_id: 1,
	user_id: 'user-1',
	user_display_name: '着席中の人',
	work_name: '',
	entered_at: Timestamp.fromMillis(1),
	until: Timestamp.fromMillis(2),
	appearance: {
		schema_version: 1,
		top_bar_color: '#000000',
		num_stars: 0,
	},
	menu_code: menuCode,
	state: 'work',
	current_state_started_at: Timestamp.fromMillis(1),
	current_state_until: Timestamp.fromMillis(2),
	cumulative_work_sec: 0,
	daily_cumulative_work_sec: 0,
	user_profile_image_url: '',
})

const firestoreMenu: Menu[] = [
	{ code: 'cocoa', name: 'ココア', image: '/images/menu_default.svg' },
	{ code: 'sample-tea', name: '紅茶', image: '/images/menu_default.svg' },
]

const setFirestore = (generalSeats: Seat[]) => {
	firestore.data = {
		menuItems: firestoreMenu,
		generalSeats,
		memberSeats: [],
		constants: {
			max_seats: 10,
			member_max_seats: 5,
			min_vacancy_rate: 0.2,
			youtube_membership_enabled: false,
			fixed_max_seats_enabled: true,
		},
		workNameTrend: { ranking: [], ranked_at: Timestamp.fromMillis(1) },
		readFailure: undefined,
		onReadError: vi.fn(),
	} as unknown as MonitorFirestoreState
}

const catalogWire = {
	schemaVersion: 1,
	items: [
		{
			number: 7,
			code: 'ended-soup',
			names: { ja: '終了したスープ' },
			image: ENDED_IMAGE,
			onSale: false,
		},
		{
			number: 116,
			code: 'sample-tea',
			names: { ja: '三桁の紅茶' },
			image: ONSALE_IMAGE,
			onSale: true,
		},
	],
}
const json = (body: unknown, status = 200) =>
	new Response(JSON.stringify(body), { status })

// next/image は、画像の src を絶対 URL に書き直す。変換を通すと /_next/image の URL になる。
const LOCAL_ICON = new URL('/images/menu_default.svg', window.location.href)
	.href
const menuIconSources = () =>
	screen.getAllByAltText('menu item').map((image) => image.getAttribute('src'))

describe('Monitor with the menu catalog', () => {
	let fetchMock: ReturnType<typeof vi.fn>

	beforeEach(() => {
		vi.useFakeTimers()
		vi.stubEnv('NEXT_PUBLIC_ROOM_CONFIG', 'DEV')
		vi.stubEnv('NEXT_PUBLIC_API_KEY', 'ci-dummy-api-key')
		vi.stubEnv('NEXT_PUBLIC_API_ENDPOINT', 'http://localhost:3000')
		fetchMock = vi.fn()
		vi.stubGlobal('fetch', fetchMock)
		vi.spyOn(console, 'log').mockImplementation(() => undefined)
		setFirestore([seat('ended-soup')])
	})
	afterEach(() => {
		vi.useRealTimers()
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
		vi.unstubAllEnvs()
	})

	const route = (catalogResponse: () => Response | Promise<Response>) => {
		fetchMock.mockImplementation((url: string) =>
			url === '/api/menu-catalog'
				? Promise.resolve(catalogResponse())
				: Promise.resolve(json({})),
		)
	}
	const settle = () => act(async () => vi.advanceTimersByTimeAsync(0))

	test('lists on-sale items by the written number and keeps the icon of an ended item on its seat', async () => {
		route(() => json({ configured: true, catalog: catalogWire }))
		render(<Monitor menuCatalogConfigured />)
		await settle()

		expect(screen.getByText('三桁の紅茶')).toBeInTheDocument()
		expect(screen.getByText('!order').nextElementSibling?.textContent).toBe(
			'116',
		)
		// 終了した品はメニュー欄にない。席の絵は残る。
		expect(screen.queryByText('終了したスープ')).not.toBeInTheDocument()
		expect(menuIconSources()).toContain(ENDED_IMAGE)
		// Firestore の menu の品は出ない。
		expect(screen.queryByText('ココア')).not.toBeInTheDocument()
		expect(screen.getByText('着席中の人')).toBeInTheDocument()
	})

	test('keeps rooms, seats and the clock running when the catalog cannot be read at startup, and recovers', async () => {
		let healthy = false
		route(() =>
			healthy
				? json({ configured: true, catalog: catalogWire })
				: json({ configured: true, catalog: null }),
		)
		render(<Monitor menuCatalogConfigured />)
		await settle()

		expect(screen.getByText('着席中の人')).toBeInTheDocument()
		expect(screen.queryByText('!order')).not.toBeInTheDocument()
		expect(screen.queryByAltText('menu item')).not.toBeInTheDocument()
		// Firestore の番号（並び順）は、一覧を使う設定のときは一時的にも出さない。
		expect(screen.queryByText('ココア')).not.toBeInTheDocument()

		healthy = true
		await act(async () => vi.advanceTimersByTimeAsync(MENU_CATALOG_RETRY_MS))
		expect(screen.getByText('三桁の紅茶')).toBeInTheDocument()
		expect(menuIconSources()).toContain(ENDED_IMAGE)
	})

	test('keeps the last catalog while later reads fail', async () => {
		let failing = false
		route(() =>
			failing
				? json({ error: 'unavailable' }, 500)
				: json({ configured: true, catalog: catalogWire }),
		)
		render(<Monitor menuCatalogConfigured />)
		await settle()
		failing = true
		await act(async () => vi.advanceTimersByTimeAsync(5 * 60_000))
		expect(screen.getByText('三桁の紅茶')).toBeInTheDocument()
		expect(menuIconSources()).toContain(ENDED_IMAGE)
	})

	test('shows an empty menu column but keeps seat icons when nothing is on sale', async () => {
		route(() =>
			json({
				configured: true,
				catalog: {
					schemaVersion: 1,
					items: catalogWire.items.map((item) => ({ ...item, onSale: false })),
				},
			}),
		)
		render(<Monitor menuCatalogConfigured />)
		await settle()
		expect(screen.queryByText('!order')).not.toBeInTheDocument()
		expect(menuIconSources()).toContain(ENDED_IMAGE)
	})

	describe('when no catalog URL is configured', () => {
		const renderUnset = async () => {
			setFirestore([seat('cocoa')])
			render(<Monitor />)
			await settle()
		}
		const expectFirestoreMenu = () => {
			expect(screen.getByText('ココア')).toBeInTheDocument()
			expect(
				screen
					.getAllByText('!order')
					.map((command) => command.nextElementSibling?.textContent),
			).toEqual(['1', '2'])
			expect(menuIconSources()).toContain(LOCAL_ICON)
		}

		test('shows the Firestore menu numbered by position, as before', async () => {
			route(() => json({ configured: false }))
			await renderUnset()
			expectFirestoreMenu()
		})

		test.each([
			['503', () => json({ error: 'unavailable' }, 503)],
			['a broken response', () => new Response('<html>', { status: 200 })],
			['an unreachable server', () => Promise.reject(new TypeError('down'))],
			[
				'a response that claims a catalog is configured',
				() => json({ configured: true, catalog: null }),
			],
		])(
			'shows the Firestore menu even if the catalog API gives %s, and never calls it',
			async (_label, response) => {
				route(response)
				await renderUnset()
				await act(async () => vi.advanceTimersByTimeAsync(10 * 60_000))
				expectFirestoreMenu()
				expect(fetchMock.mock.calls.map(([url]) => url)).not.toContain(
					'/api/menu-catalog',
				)
			},
		)
	})

	test.each([
		['a%2Esvg', 'https://images.example.com/sample%2Esvg'],
		['a fragment', 'https://images.example.com/sample.svg#top'],
		['a query', 'https://images.example.com/sample.svg?v=2'],
	])(
		'draws accepted image URLs as they are, in the menu column and on seats (%s)',
		async (_label, image) => {
			route(() =>
				json({
					configured: true,
					catalog: {
						schemaVersion: 1,
						items: [
							{
								number: 5,
								code: 'ended-soup',
								names: { ja: '見本の品' },
								image,
								onSale: true,
							},
						],
					},
				}),
			)
			render(<Monitor menuCatalogConfigured />)
			await settle()
			// メニュー欄と席の両方に、変換を通さない元の URL で出る（next/image の変換先 /_next/image にならない）。
			expect(menuIconSources()).toEqual([image, image])
		},
	)

	describe('from the server setting to the whole page', () => {
		const renderHome = async (url: string | undefined) => {
			vi.stubEnv('MENU_CATALOG_URL', url)
			// 翻訳ファイルの読み込みは、偽の時計のままだと終わらない。
			vi.useRealTimers()
			const result = await getServerSideProps({ locale: 'ja' } as never)
			vi.useFakeTimers()
			if (!('props' in result)) {
				throw new Error('unexpected result')
			}
			const props = await result.props
			const view = render(<Home {...props} />)
			await settle()
			return () => view.rerender(<Home {...props} />)
		}
		const catalogRequests = () =>
			fetchMock.mock.calls.filter(([url]) => url === '/api/menu-catalog')

		test('without a URL, the page shows the Firestore menu and never calls the catalog API', async () => {
			setFirestore([seat('cocoa')])
			route(() => json({ configured: true, catalog: catalogWire }))
			await renderHome(undefined)
			await act(async () => vi.advanceTimersByTimeAsync(10 * 60_000))
			expect(screen.getByText('ココア')).toBeInTheDocument()
			expect(screen.queryByText('三桁の紅茶')).not.toBeInTheDocument()
			expect(menuIconSources()).toEqual(Array(3).fill(LOCAL_ICON))
			expect(catalogRequests()).toEqual([])
		})

		test('with a URL, the page reads the catalog, and reads it again after recovering from a render error', async () => {
			vi.spyOn(console, 'error').mockImplementation(() => undefined)
			route(() => json({ configured: true, catalog: catalogWire }))
			const rerender = await renderHome('https://catalog.example.com/menu.json')
			expect(screen.getByText('三桁の紅茶')).toBeInTheDocument()

			try {
				clock.isBroken = true
				rerender()
				expect(screen.getByText('配信画面を表示できません')).toBeInTheDocument()
				const before = catalogRequests().length
				clock.isBroken = false
				await act(async () =>
					vi.advanceTimersByTimeAsync(RENDER_RETRY_BASE_DELAY_MS),
				)
				await settle()
				expect(catalogRequests()).toHaveLength(before + 1)
				expect(screen.getByText('三桁の紅茶')).toBeInTheDocument()
				expect(screen.queryByText('ココア')).not.toBeInTheDocument()
				expect(menuIconSources()).toContain(ENDED_IMAGE)
			} finally {
				clock.isBroken = false
			}
		})
	})
})

describe('menu catalog setting handed to the screen by the server', () => {
	afterEach(() => {
		vi.unstubAllEnvs()
	})

	test.each([
		[undefined, false],
		['', false],
		['   ', false],
		['https://catalog.example.com/private-path/menu.json', true],
	])(
		'MENU_CATALOG_URL=%j -> menuCatalogConfigured=%s, and the value never reaches the props',
		async (value, expected) => {
			vi.stubEnv('MENU_CATALOG_URL', value as string)
			if (value === undefined) {
				vi.stubEnv('MENU_CATALOG_URL', undefined as unknown as string)
			}
			const result = await getServerSideProps({ locale: 'ja' } as never)
			if (!('props' in result)) {
				throw new Error('unexpected result')
			}
			expect(
				(result.props as { menuCatalogConfigured: boolean })
					.menuCatalogConfigured,
			).toBe(expected)
			const serialized = JSON.stringify(result.props)
			expect(serialized).not.toContain('catalog.example.com')
			expect(serialized).not.toContain('private-path')
		},
	)
})
