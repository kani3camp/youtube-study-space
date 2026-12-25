import { act, renderHook } from '@testing-library/react'
import { onSnapshot } from 'firebase/firestore'
import { StrictMode } from 'react'
import {
	getMonitorFirestoreRetryDelay,
	MONITOR_FIRESTORE_RETRY_MAX_DELAY_MS,
	useMonitorFirestoreData,
} from './use-monitor-firestore-data'

type Subscription = {
	path: string
	next: (snapshot: unknown) => void
	fail: (error?: unknown) => void
	unsubscribe: ReturnType<typeof vi.fn>
}

const firestoreMocks = vi.hoisted(() => ({
	subscriptions: [] as Subscription[],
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
			const subscription: Subscription = {
				path,
				next,
				fail,
				unsubscribe: vi.fn(),
			}
			firestoreMocks.subscriptions.push(subscription)
			return subscription.unsubscribe
		},
	),
	orderBy: vi.fn(() => ({})),
	query: vi.fn((reference) => ({ withConverter: () => reference })),
}))

vi.mock('../lib/firestore', async (importOriginal) => ({
	...(await importOriginal<typeof import('../lib/firestore')>()),
	getFirebaseApp: vi.fn(() => ({})),
}))

const readPaths = [
	'menu',
	'seats',
	'member-seats',
	'work-name-trend',
	'config/constants',
] as const

const latestSubscriptions = () => {
	const latest = new Map<string, Subscription>()
	for (const subscription of firestoreMocks.subscriptions) {
		latest.set(subscription.path, subscription)
	}
	return latest
}

/** 止めていない購読 */
const liveSubscriptionPaths = () =>
	firestoreMocks.subscriptions
		.filter(({ unsubscribe }) => unsubscribe.mock.calls.length === 0)
		.map(({ path }) => path)
		.sort()

type SnapshotOverrides = {
	fromCache?: boolean
	docs?: { data: () => unknown }[]
	docChanges?: () => unknown[]
	exists?: () => boolean
	data?: () => unknown
}

const validConstants = {
	max_seats: 10,
	member_max_seats: 5,
	min_vacancy_rate: 0.2,
	youtube_membership_enabled: true,
	fixed_max_seats_enabled: false,
}

const emitSnapshot = (
	path: (typeof readPaths)[number],
	{ fromCache = false, docs = [], ...overrides }: SnapshotOverrides = {},
) => {
	latestSubscriptions()
		.get(path)
		?.next({
			metadata: { fromCache },
			...(path === 'config/constants'
				? { exists: () => true, data: () => ({ ...validConstants }) }
				: { docs, docChanges: () => docs }),
			...overrides,
		})
}

const emitAllSnapshots = (overrides?: SnapshotOverrides) => {
	act(() => {
		for (const path of readPaths) {
			emitSnapshot(path, overrides)
		}
	})
}

const failAndResubscribe = () => {
	act(() => {
		latestSubscriptions().get('menu')?.fail({ code: 'unavailable' })
	})
	act(() => {
		vi.advanceTimersByTime(1_000)
	})
}

describe('useMonitorFirestoreData recovery', () => {
	beforeEach(() => {
		firestoreMocks.subscriptions.length = 0
		vi.mocked(onSnapshot).mockClear()
		vi.useFakeTimers()
	})

	afterEach(() => {
		vi.useRealTimers()
	})

	test('resubscribes with exponential backoff and clears a transient failure only after all reads recover', () => {
		const { result } = renderHook(() => useMonitorFirestoreData())
		const firstSubscriptions = [...firestoreMocks.subscriptions]
		expect(firstSubscriptions.map(({ path }) => path).sort()).toEqual(
			[...readPaths].sort(),
		)

		act(() => {
			latestSubscriptions().get('menu')?.fail({ code: 'unavailable' })
		})
		expect(result.current.readFailure).toBe('firestore-error')
		for (const subscription of firstSubscriptions) {
			expect(subscription.unsubscribe).toHaveBeenCalledOnce()
		}

		act(() => {
			vi.advanceTimersByTime(999)
		})
		expect(firestoreMocks.subscriptions).toHaveLength(5)
		act(() => {
			vi.advanceTimersByTime(1)
		})
		expect(firestoreMocks.subscriptions).toHaveLength(10)

		act(() => {
			emitSnapshot('menu')
		})
		expect(result.current.readFailure).toBe('firestore-error')
		emitAllSnapshots()
		expect(result.current.readFailure).toBeNull()

		act(() => {
			latestSubscriptions().get('seats')?.fail({ code: 'deadline-exceeded' })
		})
		act(() => {
			vi.advanceTimersByTime(1_000)
		})
		expect(firestoreMocks.subscriptions).toHaveLength(15)
		act(() => {
			latestSubscriptions().get('seats')?.fail({ code: 'unavailable' })
		})
		act(() => {
			vi.advanceTimersByTime(1_999)
		})
		expect(firestoreMocks.subscriptions).toHaveLength(15)
		act(() => {
			vi.advanceTimersByTime(1)
		})
		expect(firestoreMocks.subscriptions).toHaveLength(20)
	})

	test.each([
		[{ code: 'permission-denied' }, 'firestore-denied'],
		[{ code: 'unauthenticated' }, 'firestore-error'],
		[new Error('unsupported document schema'), 'firestore-error'],
	] as const)('keeps subscriptions stopped for %s', (error, expectedIssue) => {
		const { result } = renderHook(() => useMonitorFirestoreData())
		const subscriptions = [...firestoreMocks.subscriptions]

		act(() => {
			latestSubscriptions().get('seats')?.fail(error)
		})

		expect(result.current.readFailure).toBe(expectedIssue)
		act(() => {
			vi.advanceTimersByTime(MONITOR_FIRESTORE_RETRY_MAX_DELAY_MS * 2)
		})
		expect(firestoreMocks.subscriptions).toHaveLength(5)
		for (const subscription of subscriptions) {
			expect(subscription.unsubscribe).toHaveBeenCalledOnce()
		}
	})

	test('does not retry when config/constants is missing', () => {
		const { result } = renderHook(() => useMonitorFirestoreData())
		vi.spyOn(console, 'error').mockImplementation(() => undefined)

		act(() => {
			emitSnapshot('config/constants', {
				exists: () => false,
				data: () => undefined,
			})
		})

		expect(result.current.readFailure).toBe('firestore-config-missing')
		act(() => {
			vi.advanceTimersByTime(MONITOR_FIRESTORE_RETRY_MAX_DELAY_MS * 2)
		})
		expect(firestoreMocks.subscriptions).toHaveLength(5)
	})

	test('listens for metadata changes on every read', () => {
		renderHook(() => useMonitorFirestoreData())
		for (const [, options] of vi.mocked(onSnapshot).mock.calls) {
			expect(options).toEqual({ includeMetadataChanges: true })
		}
	})

	test('keeps the failure while every read answers only from the cache', () => {
		const { result } = renderHook(() => useMonitorFirestoreData())
		failAndResubscribe()

		emitAllSnapshots({ fromCache: true })

		expect(result.current.readFailure).toBe('firestore-error')
		expect(result.current.constants).toBeUndefined()
	})

	test.each(readPaths)(
		'keeps the failure until the server answers for %s',
		(lastPath) => {
			const { result } = renderHook(() => useMonitorFirestoreData())
			failAndResubscribe()
			emitAllSnapshots({ fromCache: true })

			act(() => {
				for (const path of readPaths.filter((path) => path !== lastPath)) {
					emitSnapshot(path)
				}
			})
			expect(result.current.readFailure).toBe('firestore-error')

			// データがキャッシュと同じなら、変更差分のないスナップショットが届く。
			act(() => {
				emitSnapshot(lastPath, { docChanges: () => [] })
			})
			expect(result.current.readFailure).toBeNull()
		},
	)

	test('waits for the server when the first answers come from an empty cache', () => {
		const { result } = renderHook(() => useMonitorFirestoreData())
		emitAllSnapshots({
			fromCache: true,
			exists: () => false,
			data: () => undefined,
		})
		expect(result.current.readFailure).toBeNull()
		expect(result.current.seatControlSync).toBeNull()

		emitAllSnapshots()
		expect(result.current.readFailure).toBeNull()
		expect(result.current.constants).toEqual(validConstants)
		expect(result.current.seatControlSync).toEqual({ isCurrent: true })
	})

	test.each(['seats', 'member-seats', 'config/constants'] as const)(
		'is ready for seat control only while %s is in sync with the server',
		(lastPath) => {
			const { result } = renderHook(() => useMonitorFirestoreData())
			act(() => {
				for (const path of readPaths.filter((path) => path !== lastPath)) {
					emitSnapshot(path)
				}
			})
			expect(result.current.seatControlSync).toBeNull()
			for (const fromCache of [false, true, false]) {
				act(() => {
					emitSnapshot(lastPath, { fromCache, docChanges: () => [] })
				})
				expect(result.current.seatControlSync !== null).toBe(!fromCache)
			}

			act(() => {
				latestSubscriptions().get('menu')?.fail({ code: 'unavailable' })
			})
			expect(result.current.seatControlSync).toBeNull()
		},
	)

	test('keeps showing data while the connection is lost', () => {
		const { result } = renderHook(() => useMonitorFirestoreData())
		const docs = [{ data: () => ({ seat_id: 1 }) }]
		emitAllSnapshots()
		act(() => {
			emitSnapshot('seats', { docs })
		})
		emitAllSnapshots({ fromCache: true, docChanges: () => [] })
		expect(result.current.readFailure).toBeNull()
		expect(result.current.generalSeats).toEqual([{ seat_id: 1 }])
	})

	test('adopts server data that matches the skipped cache answer', () => {
		const { result } = renderHook(() => useMonitorFirestoreData())
		failAndResubscribe()
		const docs = [{ data: () => ({ seat_id: 1 }) }]
		act(() => {
			emitSnapshot('seats', { docs, fromCache: true })
			emitSnapshot('member-seats', { docs, fromCache: true })
		})
		expect(result.current.generalSeats).toEqual([])
		expect(result.current.memberSeats).toEqual([])

		act(() => {
			emitSnapshot('seats', { docs, docChanges: () => [] })
			emitSnapshot('member-seats', { docs, docChanges: () => [] })
		})
		expect(result.current.generalSeats).toEqual([{ seat_id: 1 }])
		expect(result.current.memberSeats).toEqual([{ seat_id: 1 }])
	})

	test('does not treat a config document absent from the cache as a missing config', () => {
		const { result } = renderHook(() => useMonitorFirestoreData())
		failAndResubscribe()
		act(() => {
			emitSnapshot('config/constants', {
				fromCache: true,
				exists: () => false,
				data: () => undefined,
			})
		})
		emitAllSnapshots()

		expect(result.current.readFailure).toBeNull()
	})

	test('recovers when the server answers with an ignored trend document', () => {
		vi.spyOn(console, 'warn').mockImplementation(() => undefined)
		const { result } = renderHook(() => useMonitorFirestoreData())
		failAndResubscribe()
		act(() => {
			for (const path of readPaths) {
				emitSnapshot(
					path,
					path === 'work-name-trend'
						? { docs: [{ data: () => ({ ranking: null }) }] }
						: {},
				)
			}
		})

		expect(result.current.readFailure).toBeNull()
		expect(result.current.workNameTrend.ranking).toEqual([])
	})

	test('does not render again for metadata-only updates while in sync', () => {
		let renderCount = 0
		const { result } = renderHook(() => {
			renderCount += 1
			return useMonitorFirestoreData()
		})
		const docs = [{ data: () => ({ seat_id: 1 }) }]
		emitAllSnapshots()
		act(() => {
			emitSnapshot('seats', { docs })
			emitSnapshot('member-seats', { docs })
		})
		const before = result.current
		const renderCountBefore = renderCount

		const emitMetadataOnly = (fromCache: boolean) =>
			act(() => {
				for (const path of readPaths) {
					emitSnapshot(path, { docs, fromCache, docChanges: () => [] })
				}
			})
		emitMetadataOnly(false)
		expect(renderCount).toBe(renderCountBefore)
		expect(result.current).toBe(before)

		// 回線が切れて戻っても、席の一覧と設定は同じ参照のまま。
		emitMetadataOnly(true)
		emitMetadataOnly(false)
		expect(result.current).toEqual({
			...before,
			seatControlSync: { isCurrent: true },
		})
		for (const key of ['generalSeats', 'memberSeats', 'constants'] as const) {
			expect(result.current[key]).toBe(before[key])
		}
	})

	test('cancels a pending retry on unmount', () => {
		const view = renderHook(() => useMonitorFirestoreData())
		act(() => {
			latestSubscriptions().get('menu')?.fail({ code: 'unavailable' })
		})
		expect(vi.getTimerCount()).toBe(1)
		view.unmount()
		expect(vi.getTimerCount()).toBe(0)

		act(() => {
			vi.advanceTimersByTime(MONITOR_FIRESTORE_RETRY_MAX_DELAY_MS * 2)
		})
		expect(firestoreMocks.subscriptions).toHaveLength(5)
	})

	test('keeps exactly one live subscription per read through repeated failures, and leaves nothing behind on unmount', () => {
		const view = renderHook(() => useMonitorFirestoreData())
		for (let failures = 0; failures < 100; failures += 1) {
			failAndResubscribe()
			expect(liveSubscriptionPaths()).toEqual([...readPaths].sort())
			emitAllSnapshots()
			expect(view.result.current.readFailure).toBeNull()
		}

		view.unmount()
		expect(liveSubscriptionPaths()).toEqual([])
		expect(vi.getTimerCount()).toBe(0)
	})

	test('leaves one live subscription per read when StrictMode mounts twice', () => {
		const view = renderHook(() => useMonitorFirestoreData(), {
			wrapper: StrictMode,
		})
		expect(firestoreMocks.subscriptions).toHaveLength(readPaths.length * 2)
		expect(liveSubscriptionPaths()).toEqual([...readPaths].sort())

		view.unmount()
		expect(liveSubscriptionPaths()).toEqual([])
	})
})

test('retry delay is capped', () => {
	expect(getMonitorFirestoreRetryDelay(0)).toBe(1_000)
	expect(getMonitorFirestoreRetryDelay(1)).toBe(2_000)
	expect(getMonitorFirestoreRetryDelay(20)).toBe(
		MONITOR_FIRESTORE_RETRY_MAX_DELAY_MS,
	)
})
