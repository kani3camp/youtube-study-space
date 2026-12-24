import { act, render, screen } from '@testing-library/react'
import { type QueryDocumentSnapshot, Timestamp } from 'firebase/firestore'
import type { ReactNode } from 'react'
import { MONITOR_FIRESTORE_RETRY_MAX_DELAY_MS } from '../hooks/use-monitor-firestore-data'
import { MAX_SEATS_RETRY_BASE_DELAY_MS } from '../lib/desired-max-seats-sender'
import { firestoreConstantsConverter } from '../lib/firestore'
import Home, { Monitor } from '../pages/index'
import {
	numSeatsInGeneralAllBasicRooms,
	numSeatsInMemberAllBasicRooms,
} from '../rooms/rooms-config'
import { RENDER_RETRY_BASE_DELAY_MS } from './RecoveringErrorBoundary'

const firestoreMocks = vi.hoisted(() => ({
	subscriptions: new Map<
		string,
		{
			next: (snapshot: unknown) => void
			fail: (error?: unknown) => void
			unsubscribe: ReturnType<typeof vi.fn>
		}
	>(),
}))

vi.mock('firebase/firestore', async (importOriginal) => ({
	...(await importOriginal<typeof import('firebase/firestore')>()),
	collection: vi.fn((_db, path: string) => ({ path })),
	doc: vi.fn((_db, collectionName: string, id: string) => ({
		withConverter: () => ({ path: `${collectionName}/${id}` }),
	})),
	getFirestore: vi.fn(() => ({})),
	onSnapshot: vi.fn(
		(
			{ path }: { path: string },
			_options: unknown,
			next: (snapshot: unknown) => void,
			fail: (error?: unknown) => void,
		) => {
			const unsubscribe = vi.fn()
			firestoreMocks.subscriptions.set(path, { next, fail, unsubscribe })
			return unsubscribe
		},
	),
	orderBy: vi.fn(() => ({})),
	query: vi.fn((reference) => ({ withConverter: () => reference })),
}))

vi.mock('next/router', () => ({
	useRouter: () => ({ query: {} }),
}))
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
vi.mock('./MenuDisplay', () => ({ default: () => null }))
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
vi.mock('../lib/firestore', async (importOriginal) => ({
	...(await importOriginal<typeof import('../lib/firestore')>()),
	getFirebaseApp: vi.fn(() => ({})),
}))

/** 変更差分のあるサーバー応答として届ける。 */
const emitDocs = (path: string, docs: { data: () => unknown }[]) =>
	firestoreMocks.subscriptions.get(path)?.next({
		metadata: { fromCache: false },
		docs,
		docChanges: () => docs,
	})

/** Firestore に保存された形の文書を、実際の変換処理を通して届ける。 */
const emitConstantsDocument = (
	document: Record<string, unknown>,
	fromCache = false,
) =>
	firestoreMocks.subscriptions.get('config/constants')?.next({
		metadata: { fromCache },
		exists: () => true,
		data: () =>
			firestoreConstantsConverter.fromFirestore(
				{ data: () => document } as unknown as QueryDocumentSnapshot,
				{},
			),
	})

const emitEmptySeats = () => {
	emitDocs('seats', [])
	emitDocs('member-seats', [])
}

describe('Monitor Firestore failure boundary', () => {
	beforeEach(() => {
		firestoreMocks.subscriptions.clear()
		process.env.NEXT_PUBLIC_API_KEY = 'ci-dummy-api-key'
		vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true }))
	})
	afterEach(() => vi.unstubAllGlobals())

	const readPaths = [
		'menu',
		'seats',
		'member-seats',
		'work-name-trend',
		'config/constants',
	]

	test.each(readPaths)(
		'stops all Firestore listeners when %s fails',
		(path) => {
			render(<Monitor />)
			expect([...firestoreMocks.subscriptions.keys()].sort()).toEqual(
				[...readPaths].sort(),
			)

			act(() => {
				firestoreMocks.subscriptions
					.get(path)
					?.fail({ code: 'permission-denied' })
			})

			expect(screen.getByText('配信画面を表示できません')).toBeInTheDocument()
			expect(fetch).toHaveBeenCalledExactlyOnceWith(
				'/api/monitor-auth-required',
				{
					method: 'POST',
					headers: { 'X-Monitor-Auth-Required': 'firestore-denied' },
					credentials: 'omit',
				},
			)
			for (const { unsubscribe } of firestoreMocks.subscriptions.values()) {
				expect(unsubscribe).toHaveBeenCalledOnce()
			}
		},
	)

	test('reports connectivity failures without diagnosing them as missing permissions', () => {
		render(<Monitor />)
		act(() =>
			firestoreMocks.subscriptions.get('menu')?.fail({ code: 'unavailable' }),
		)
		expect(fetch).toHaveBeenCalledExactlyOnceWith(
			'/api/monitor-auth-required',
			{
				method: 'POST',
				headers: { 'X-Monitor-Auth-Required': 'firestore-error' },
				credentials: 'omit',
			},
		)
		for (const { unsubscribe } of firestoreMocks.subscriptions.values()) {
			expect(unsubscribe).toHaveBeenCalledOnce()
		}
	})

	test('automatically restores the monitor after all subscriptions recover from a transient failure', () => {
		vi.useFakeTimers()
		try {
			render(<Monitor />)
			act(() => {
				firestoreMocks.subscriptions.get('menu')?.fail({ code: 'unavailable' })
			})
			expect(screen.getByText('配信画面を表示できません')).toBeInTheDocument()

			act(() => {
				vi.advanceTimersByTime(1_000)
			})
			act(() => {
				for (const path of readPaths) {
					if (path === 'config/constants') {
						emitConstantsDocument({
							'max-seats': 10,
							'member-max-seats': 5,
							'min-vacancy-rate': 0.2,
							'youtube-membership-enabled': false,
							'fixed-max-seats-enabled': true,
						})
					} else {
						emitDocs(path, [])
					}
				}
			})

			expect(
				screen.queryByText('配信画面を表示できません'),
			).not.toBeInTheDocument()
		} finally {
			vi.useRealTimers()
		}
	})

	test('stops all Firestore listeners when the monitor unmounts', () => {
		const view = render(<Monitor />)
		view.unmount()

		expect(firestoreMocks.subscriptions.size).toBe(readPaths.length)
		for (const { unsubscribe } of firestoreMocks.subscriptions.values()) {
			expect(unsubscribe).toHaveBeenCalledOnce()
		}
	})

	test('stops the listeners when the whole monitor cannot be rendered, and subscribes again once it can', () => {
		vi.useFakeTimers()
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
		try {
			const view = render(<Home />)
			const firstSubscriptions = [...firestoreMocks.subscriptions.values()]
			clock.isBroken = true
			view.rerender(<Home />)
			expect(screen.getByText('配信画面を表示できません')).toBeInTheDocument()
			for (const { unsubscribe } of firstSubscriptions) {
				expect(unsubscribe).toHaveBeenCalledOnce()
			}

			clock.isBroken = false
			firestoreMocks.subscriptions.clear()
			act(() => {
				vi.advanceTimersByTime(RENDER_RETRY_BASE_DELAY_MS)
			})
			expect(
				screen.queryByText('配信画面を表示できません'),
			).not.toBeInTheDocument()
			expect([...firestoreMocks.subscriptions.keys()].sort()).toEqual(
				[...readPaths].sort(),
			)
			for (const { unsubscribe } of firestoreMocks.subscriptions.values()) {
				expect(unsubscribe).not.toHaveBeenCalled()
			}
		} finally {
			clock.isBroken = false
			vi.useRealTimers()
			vi.restoreAllMocks()
		}
	})

	test('routes a seat document that cannot be converted to the read error path', () => {
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
		render(<Monitor />)
		act(() =>
			emitDocs('seats', [
				{
					data: () => {
						throw new Error('unsupported seat schema')
					},
				},
			]),
		)
		expect(screen.getByText('配信画面を表示できません')).toBeInTheDocument()
		expect(fetch).toHaveBeenCalledExactlyOnceWith(
			'/api/monitor-auth-required',
			expect.objectContaining({
				headers: { 'X-Monitor-Auth-Required': 'firestore-error' },
			}),
		)
	})

	test('keeps the monitor running when the max seats request cannot be sent', async () => {
		const consoleError = vi
			.spyOn(console, 'error')
			.mockImplementation(() => undefined)
		vi.stubEnv('NEXT_PUBLIC_ROOM_CONFIG', 'DEV')
		vi.stubEnv('NEXT_PUBLIC_API_KEY', undefined)
		render(<Monitor />)
		await act(async () => {
			emitEmptySeats()
			emitConstantsDocument({
				'max-seats': 1,
				'member-max-seats': 1,
				'min-vacancy-rate': 0.2,
				'youtube-membership-enabled': true,
				'fixed-max-seats-enabled': false,
			})
		})
		expect(consoleError).toHaveBeenCalledWith(
			'request failed',
			expect.any(Error),
		)
		expect(
			screen.queryByText('配信画面を表示できません'),
		).not.toBeInTheDocument()
		expect(fetch).not.toHaveBeenCalled()
		for (const { unsubscribe } of firestoreMocks.subscriptions.values()) {
			expect(unsubscribe).not.toHaveBeenCalled()
		}
		vi.unstubAllEnvs()
	})

	test('routes a room config failure while reviewing max seats to the read error path', async () => {
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
		vi.stubEnv('NEXT_PUBLIC_ROOM_CONFIG', 'INVALID')
		render(<Monitor />)
		await act(async () =>
			emitConstantsDocument({
				'max-seats': 10,
				'member-max-seats': 5,
				'min-vacancy-rate': 0.2,
				'youtube-membership-enabled': true,
				'fixed-max-seats-enabled': false,
			}),
		)
		expect(screen.getByText('配信画面を表示できません')).toBeInTheDocument()
		vi.unstubAllEnvs()
	})
})

const sampleSeat = {
	seat_id: 1,
	user_id: 'user',
	user_display_name: 'name',
	work_name: '',
	entered_at: Timestamp.fromMillis(1),
	until: Timestamp.fromMillis(2),
	appearance: { schema_version: 1, top_bar_color: '#000000', num_stars: 0 },
	menu_code: '',
	state: 'work',
}

describe('max seats control from config/constants', () => {
	const basicRoomSeats = () => ({
		desired_max_seats: numSeatsInGeneralAllBasicRooms(),
		desired_member_max_seats: numSeatsInMemberAllBasicRooms(),
	})
	const constantsDocument = (overrides: Record<string, unknown> = {}) => ({
		'max-seats': basicRoomSeats().desired_max_seats,
		'member-max-seats': basicRoomSeats().desired_member_max_seats,
		'min-vacancy-rate': 0.2,
		'youtube-membership-enabled': true,
		'fixed-max-seats-enabled': true,
		...overrides,
	})
	const maxSeatsRequests = () =>
		vi
			.mocked(fetch)
			.mock.calls.filter(([url]) =>
				String(url).endsWith('/set_desired_max_seats'),
			)
			.map(([, init]) => JSON.parse(String(init?.body)))

	beforeEach(() => {
		firestoreMocks.subscriptions.clear()
		vi.useFakeTimers()
		vi.stubEnv('NEXT_PUBLIC_ROOM_CONFIG', 'DEV')
		vi.stubEnv('NEXT_PUBLIC_API_KEY', 'ci-dummy-api-key')
		vi.stubGlobal(
			'fetch',
			vi.fn().mockResolvedValue({ ok: true, json: async () => ({}) }),
		)
		vi.spyOn(console, 'log').mockImplementation(() => undefined)
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
	})
	afterEach(() => {
		vi.useRealTimers()
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
		vi.unstubAllEnvs()
	})

	test.each([
		['max-seats', undefined],
		['member-max-seats', undefined],
		['min-vacancy-rate', undefined],
		['youtube-membership-enabled', undefined],
		['fixed-max-seats-enabled', undefined],
		['fixed-max-seats-enabled', 'true'],
	])(
		'stops without retrying or requesting seats when %s is %j',
		async (field, value) => {
			render(<Monitor />)
			const subscriptions = [...firestoreMocks.subscriptions.values()]

			// 検証がなければ希望席数の送信が起きるよう、現在の席数をずらしておく。
			await act(async () => {
				emitConstantsDocument(
					constantsDocument({
						'max-seats': 1,
						'member-max-seats': 1,
						[field]: value,
					}),
				)
			})
			await act(async () => {
				vi.advanceTimersByTime(MONITOR_FIRESTORE_RETRY_MAX_DELAY_MS * 2)
			})

			expect(screen.getByText('配信画面を表示できません')).toBeInTheDocument()
			expect(maxSeatsRequests()).toEqual([])
			for (const { unsubscribe } of subscriptions) {
				expect(unsubscribe).toHaveBeenCalledOnce()
			}
			expect([...firestoreMocks.subscriptions.values()]).toEqual(subscriptions)
		},
	)

	test.each([
		['general', 'fixed', { 'max-seats': 1 }],
		['member', 'fixed', { 'member-max-seats': 1 }],
		[
			'general',
			'variable',
			{ 'max-seats': 1, 'fixed-max-seats-enabled': false },
		],
		[
			'member',
			'variable',
			{ 'member-max-seats': 1, 'fixed-max-seats-enabled': false },
		],
	])(
		'requests %s seats once in %s mode even after the API writes desired-*',
		async (_seatType, _mode, overrides) => {
			render(<Monitor />)
			await act(async () => {
				emitEmptySeats()
				emitConstantsDocument(constantsDocument(overrides))
			})
			expect(maxSeatsRequests()).toEqual([basicRoomSeats()])

			await act(async () => {
				emitConstantsDocument(
					constantsDocument({ ...overrides, 'desired-max-seats': 1 }),
				)
			})
			await act(async () => {
				emitConstantsDocument(
					constantsDocument({
						...overrides,
						'desired-max-seats': 1,
						'desired-member-max-seats': 1,
					}),
				)
			})
			expect(maxSeatsRequests()).toHaveLength(1)

			await act(async () => {
				emitConstantsDocument(
					constantsDocument({
						...overrides,
						'max-seats': 2,
						'member-max-seats': 2,
					}),
				)
			})
			expect(maxSeatsRequests()).toHaveLength(2)
		},
	)

	test('does not take seats that have not arrived for an empty room', async () => {
		// 席を増やしてある状態で画面を開き直す。基本の部屋の席数では、在席の人数に足りない。
		const { desired_max_seats: basicSeats } = basicRoomSeats()
		const seatedUsers = Array.from({ length: basicSeats }, (_, index) => ({
			data: () => ({ ...sampleSeat, seat_id: index + 1 }),
		}))
		render(<Monitor />)
		await act(async () => {
			emitConstantsDocument(
				constantsDocument({
					'max-seats': 999,
					'fixed-max-seats-enabled': false,
				}),
			)
			emitDocs('member-seats', [])
		})
		expect(maxSeatsRequests()).toEqual([])

		await act(async () => {
			emitDocs('seats', seatedUsers)
		})
		expect(maxSeatsRequests()).toHaveLength(1)
		expect(maxSeatsRequests()[0].desired_max_seats).toBeGreaterThan(basicSeats)
	})

	test('does not resend when the retry comes due after the SDK reports a disconnection but before React renders', async () => {
		const variableSeats = constantsDocument({
			'max-seats': 999,
			'fixed-max-seats-enabled': false,
		})
		const emitSeatsMetadata = (fromCache: boolean) =>
			firestoreMocks.subscriptions.get('seats')?.next({
				metadata: { fromCache },
				docs: [],
				docChanges: () => [],
			})
		vi.mocked(fetch).mockRejectedValueOnce(new TypeError('Failed to fetch'))
		render(<Monitor />)
		await act(async () => {
			emitEmptySeats()
			emitConstantsDocument(variableSeats)
		})
		expect(maxSeatsRequests()).toHaveLength(1)

		// act の中では描画が保留されるため、通知の直後に待ち時間が満了した状態になる。
		act(() => {
			emitSeatsMetadata(true)
			vi.advanceTimersByTime(MAX_SEATS_RETRY_BASE_DELAY_MS)
			expect(maxSeatsRequests()).toHaveLength(1)
			// 描画の前に同期し直しても、改めて決めた値で要求を再開する。
			emitSeatsMetadata(false)
		})
		await act(() => vi.advanceTimersByTimeAsync(0))
		expect(maxSeatsRequests()).toEqual([basicRoomSeats(), basicRoomSeats()])
	})

	test.each([
		['asks once more', 400, 2],
		['does not repeat the request', 200, 1],
	])(
		'%s when the answer %i to the request before a reconnection arrives after it',
		async (_, status, numRequests) => {
			let answer: (response: Response) => void = () => undefined
			vi.mocked(fetch).mockReturnValueOnce(
				new Promise((resolve) => {
					answer = resolve
				}),
			)
			const document = constantsDocument({ 'member-max-seats': 1 })
			render(<Monitor />)
			await act(async () => {
				emitEmptySeats()
				emitConstantsDocument(document)
			})
			await act(async () => {
				emitConstantsDocument(document, true)
			})
			await act(async () => {
				emitConstantsDocument(document)
			})
			expect(maxSeatsRequests()).toHaveLength(1)

			await act(async () => {
				answer(new Response('{}', { status }))
				await vi.advanceTimersByTimeAsync(10 * 60_000)
			})
			expect(maxSeatsRequests()).toHaveLength(numRequests)
		},
	)

	test('holds a failed request while disconnected and asks again only for the seats after reconnecting', async () => {
		const failedRequest = () => Promise.reject(new TypeError('Failed to fetch'))
		const variableSeats = constantsDocument({
			'max-seats': 999,
			'fixed-max-seats-enabled': false,
		})
		const emitMetadataOnly = (path: string, fromCache: boolean) =>
			firestoreMocks.subscriptions.get(path)?.next({
				metadata: { fromCache },
				docs: [],
				docChanges: () => [],
			})
		vi.mocked(fetch).mockImplementation(failedRequest)
		render(<Monitor />)
		await act(async () => {
			emitEmptySeats()
			emitConstantsDocument(variableSeats)
		})
		expect(maxSeatsRequests()).toEqual([basicRoomSeats()])

		// 切断を検知した後は、API がつながっても送り直さない。
		await act(async () => {
			emitMetadataOnly('seats', true)
			emitMetadataOnly('member-seats', true)
			emitConstantsDocument(variableSeats, true)
		})
		vi.mocked(fetch).mockImplementation(async () => new Response('{}'))
		await act(() => vi.advanceTimersByTimeAsync(10 * 60_000))
		expect(maxSeatsRequests()).toHaveLength(1)

		// 切断中に席が埋まっていた。設定と両方の席がそろってから、増えた人数で求める。
		const { desired_max_seats: basicSeats } = basicRoomSeats()
		await act(async () => {
			emitConstantsDocument(variableSeats)
			emitMetadataOnly('member-seats', false)
		})
		expect(maxSeatsRequests()).toHaveLength(1)
		await act(async () => {
			emitDocs(
				'seats',
				Array.from({ length: basicSeats }, (_, index) => ({
					data: () => ({ ...sampleSeat, seat_id: index + 1 }),
				})),
			)
		})
		expect(maxSeatsRequests()).toHaveLength(2)
		expect(maxSeatsRequests()[1].desired_max_seats).toBeGreaterThan(basicSeats)
	})

	test('does not request seats from cached data while recovering', async () => {
		render(<Monitor />)
		act(() => {
			firestoreMocks.subscriptions.get('seats')?.fail({ code: 'unavailable' })
		})
		act(() => {
			vi.advanceTimersByTime(1_000)
		})

		const staleDocument = constantsDocument({ 'max-seats': 1 })
		await act(async () => {
			for (const path of ['menu', 'seats', 'member-seats', 'work-name-trend']) {
				emitDocs(path, [])
			}
			emitConstantsDocument(staleDocument, true)
		})
		expect(screen.getByText('配信画面を表示できません')).toBeInTheDocument()
		expect(maxSeatsRequests()).toEqual([])

		await act(async () => {
			emitConstantsDocument(constantsDocument())
		})
		expect(
			screen.queryByText('配信画面を表示できません'),
		).not.toBeInTheDocument()
		expect(maxSeatsRequests()).toEqual([])
	})
})
