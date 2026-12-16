import { act, renderHook } from '@testing-library/react'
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

const emitSuccessfulSnapshot = (subscription: Subscription) => {
	if (subscription.path === 'config/constants') {
		subscription.next({
			exists: () => true,
			data: () => ({
				max_seats: 10,
				member_max_seats: 5,
				min_vacancy_rate: 0.2,
				youtube_membership_enabled: true,
				fixed_max_seats_enabled: false,
			}),
		})
		return
	}
	subscription.next({ docs: [] })
}

const emitAllSuccessfulSnapshots = () => {
	act(() => {
		for (const subscription of latestSubscriptions().values()) {
			emitSuccessfulSnapshot(subscription)
		}
	})
}

describe('useMonitorFirestoreData recovery', () => {
	beforeEach(() => {
		firestoreMocks.subscriptions.length = 0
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
			emitSuccessfulSnapshot(latestSubscriptions().get('menu') as Subscription)
		})
		expect(result.current.readFailure).toBe('firestore-error')
		emitAllSuccessfulSnapshots()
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
			latestSubscriptions()
				.get('config/constants')
				?.next({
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

	test('cancels a pending retry on unmount', () => {
		const view = renderHook(() => useMonitorFirestoreData())
		act(() => {
			latestSubscriptions().get('menu')?.fail({ code: 'unavailable' })
		})
		view.unmount()

		act(() => {
			vi.advanceTimersByTime(MONITOR_FIRESTORE_RETRY_MAX_DELAY_MS * 2)
		})
		expect(firestoreMocks.subscriptions).toHaveLength(5)
	})
})

test('retry delay is capped', () => {
	expect(getMonitorFirestoreRetryDelay(0)).toBe(1_000)
	expect(getMonitorFirestoreRetryDelay(1)).toBe(2_000)
	expect(getMonitorFirestoreRetryDelay(20)).toBe(
		MONITOR_FIRESTORE_RETRY_MAX_DELAY_MS,
	)
})
