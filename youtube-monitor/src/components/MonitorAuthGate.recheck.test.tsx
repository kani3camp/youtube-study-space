import { act, render, screen } from '@testing-library/react'
import type { User } from 'firebase/auth'
import { MONITOR_ACCESS_RETRY_MAX_DELAY_MS } from '../lib/monitor-auth'
import MonitorAuthGate from './MonitorAuthGate'

// 認証の監視と Firestore のエラーの分類は本物を使い、SDK の応答だけを差し替える。
const mocks = vi.hoisted(() => ({
	getDocFromServer: vi.fn(),
	tokenObserver: undefined as ((user: User | null) => void) | undefined,
}))
vi.mock('firebase/auth', () => ({
	browserLocalPersistence: {},
	getAuth: () => ({}),
	setPersistence: async () => undefined,
	onIdTokenChanged: (_auth: unknown, next: (user: User | null) => void) => {
		mocks.tokenObserver = next
		return () => undefined
	},
}))
vi.mock('firebase/firestore', async (importOriginal) => ({
	...(await importOriginal<typeof import('firebase/firestore')>()),
	getFirestore: () => ({}),
	doc: () => ({}),
	getDocFromServer: mocks.getDocFromServer,
}))
vi.mock('../lib/firestore', () => ({ getFirebaseApp: () => ({}) }))

const existing = { exists: () => true }
const user = { uid: 'monitor-user' } as User
const advance = (milliseconds: number) =>
	act(async () => {
		await vi.advanceTimersByTimeAsync(milliseconds)
	})
const refreshToken = async () => {
	mocks.tokenObserver?.(user)
	await advance(0)
}
const notices = () =>
	vi
		.mocked(fetch)
		.mock.calls.map(([, init]) =>
			new Headers(init?.headers).get('X-Monitor-Auth-Required'),
		)

describe('MonitorAuthGate when access is checked again after a token refresh', () => {
	beforeEach(async () => {
		vi.useFakeTimers()
		vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true }))
		mocks.getDocFromServer.mockReset().mockResolvedValue(existing)
		render(<MonitorAuthGate>monitor</MonitorAuthGate>)
		await advance(0)
		await refreshToken()
		expect(screen.getByText('monitor')).toBeInTheDocument()
	})
	afterEach(() => {
		vi.useRealTimers()
		vi.unstubAllGlobals()
	})

	test('keeps the monitor through a connection failure without a notice', async () => {
		mocks.getDocFromServer.mockRejectedValue({ code: 'unavailable' })
		await refreshToken()
		await advance(5 * 60_000)
		expect(screen.getByText('monitor')).toBeInTheDocument()
		expect(notices()).toEqual([])
		expect(vi.getTimerCount()).toBe(1)

		mocks.getDocFromServer.mockResolvedValue(existing)
		await advance(MONITOR_ACCESS_RETRY_MAX_DELAY_MS)
		expect(screen.getByText('monitor')).toBeInTheDocument()
		expect(vi.getTimerCount()).toBe(0)
	})

	const lasting = [
		['unauthenticated', { code: 'unauthenticated' }, 'firestore-error'],
		['permission-denied', { code: 'permission-denied' }, 'firestore-denied'],
		['an unexpected error', new Error('unexpected'), 'firestore-error'],
		['a missing config', undefined, 'firestore-config-missing'],
	] as const
	const respondWith = (error: unknown) =>
		error === undefined
			? mocks.getDocFromServer.mockResolvedValue({ exists: () => false })
			: mocks.getDocFromServer.mockRejectedValue(error)

	const expectClosed = (issue: string) => {
		expect(screen.queryByText('monitor')).not.toBeInTheDocument()
		expect(screen.getByText('認証に失敗しました')).toBeInTheDocument()
		expect(notices()).toEqual([issue])
		expect(vi.getTimerCount()).toBe(0)
	}

	test.each(lasting)(
		'closes the monitor and reports %s at once',
		async (_name, error, issue) => {
			respondWith(error)
			await refreshToken()
			expectClosed(issue)
		},
	)

	test.each(lasting)(
		'closes the monitor when a connection failure turns into %s',
		async (_name, error, issue) => {
			mocks.getDocFromServer.mockRejectedValue({ code: 'unavailable' })
			await refreshToken()
			respondWith(error)
			await advance(MONITOR_ACCESS_RETRY_MAX_DELAY_MS)
			expectClosed(issue)
		},
	)
})
