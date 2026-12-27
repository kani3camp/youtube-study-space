import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import available from '../../../docs/mypage/fixtures/available.json'
import {
	createLoader,
	ResponseTimeoutError,
	type TokenSource,
} from '../features/mypage/client'
import { MaintenanceMonitor } from '../maintenance'
import { BrowserRuntime, type BrowserSession } from '../runtime'
import { linkSignals } from './abort-signal'

const reference = 'a'.repeat(64)
const channel = {
	purpose: 'login',
	displayName: 'Synthetic channel',
	handle: null,
	avatarUrl: null,
	confirmationRef: reference,
}

// 呼び出し側の信号に残っている聞き手の数を数える。
function tracked() {
	const controller = new AbortController()
	const { signal } = controller
	const listeners = new Set<unknown>()
	const add = signal.addEventListener.bind(signal)
	const remove = signal.removeEventListener.bind(signal)
	signal.addEventListener = (
		type: string,
		listener: EventListenerOrEventListenerObject,
		options?: boolean | AddEventListenerOptions,
	) => {
		listeners.add(listener)
		add(type, listener, options)
	}
	signal.removeEventListener = (
		type: string,
		listener: EventListenerOrEventListenerObject,
	) => {
		listeners.delete(listener)
		remove(type, listener)
	}
	return { controller, signal, listeners }
}

function sessionFixture(initial: string | null = null) {
	let uid = initial
	const session: BrowserSession & TokenSource = {
		currentUID: () => uid,
		idToken: async () => 'synthetic-id',
		appCheck: async () => 'synthetic-app',
		subscribe: () => () => {},
		recheck: async () => uid,
		signIn: async () => {
			uid = 'synthetic'
			return uid
		},
		signOut: async () => {
			uid = null
		},
	}
	return session
}

// 本物のfetchと同じく、中断されるまで応答しない通信。
function pending() {
	const signals: AbortSignal[] = []
	const request = vi.fn<typeof fetch>((_, init) => {
		const signal = init?.signal as AbortSignal
		signals.push(signal)
		return new Promise((_, reject) => {
			signal.addEventListener('abort', () => reject(signal.reason))
		})
	})
	return { request, signals }
}

function timeouts() {
	const started = new Map<number, AbortController>()
	vi.spyOn(AbortSignal, 'timeout').mockImplementation((ms) => {
		const controller = new AbortController()
		started.set(ms, controller)
		return controller.signal
	})
	return (ms: number) =>
		started.get(ms)?.abort(new DOMException('timed out', 'TimeoutError'))
}

async function settle() {
	for (let i = 0; i < 20; i++) await Promise.resolve()
}

const newRuntime = (request: typeof fetch) =>
	new BrowserRuntime(sessionFixture(), { privacy: 'p1', terms: 't1' }, request)

const nativeAny = Object.getOwnPropertyDescriptor(AbortSignal, 'any')

afterEach(() => {
	if (nativeAny) Object.defineProperty(AbortSignal, 'any', nativeAny)
	vi.restoreAllMocks()
})

describe.each([
	{ browser: 'with AbortSignal.any', supported: true },
	{ browser: 'without AbortSignal.any', supported: false },
])('in a browser $browser', ({ supported }) => {
	beforeEach(() => {
		if (!supported) Reflect.deleteProperty(AbortSignal, 'any')
		expect(typeof AbortSignal.any).toBe(supported ? 'function' : 'undefined')
	})

	describe('linked signals', () => {
		it.each([0, 1])('abort once with the reason of signal %i', (index) => {
			const sources = [new AbortController(), new AbortController()]
			const { signal } = linkSignals(sources.map((source) => source.signal))
			const aborted = vi.fn()
			signal.addEventListener('abort', aborted)
			expect(signal.aborted).toBe(false)
			const reason = new DOMException('timed out', 'TimeoutError')
			sources[index].abort(reason)
			sources[1 - index].abort(new Error('late'))
			expect(signal.aborted).toBe(true)
			expect(signal.reason).toBe(reason)
			expect(aborted).toHaveBeenCalledOnce()
		})

		it('start aborted with the first aborted reason and leave no listeners', () => {
			const open = tracked()
			const first = new Error('first')
			const { signal } = linkSignals([
				open.signal,
				AbortSignal.abort(first),
				AbortSignal.abort(new Error('second')),
			])
			expect(signal.aborted).toBe(true)
			expect(signal.reason).toBe(first)
			expect(open.listeners.size).toBe(0)
		})

		it('leave no listeners after an abort or a release', () => {
			const a = tracked()
			const b = tracked()
			linkSignals([a.signal, b.signal])
			a.controller.abort()
			expect([a.listeners.size, b.listeners.size]).toEqual([0, 0])
			const c = tracked()
			const linked = linkSignals([c.signal])
			linked.release()
			linked.release()
			expect(c.listeners.size).toBe(0)
		})

		it('keep the TimeoutError of a real timeout', async () => {
			const { signal } = linkSignals([
				new AbortController().signal,
				AbortSignal.timeout(1),
			])
			await vi.waitFor(() => expect(signal.aborted).toBe(true))
			expect(signal.reason).toMatchObject({ name: 'TimeoutError' })
		})
	})

	it('starts and confirms a login without leaving listeners', async () => {
		const runtime = newRuntime(async (path) => {
			if (path === '/api/auth/youtube/start')
				return Response.json({
					authorizationUrl: 'https://accounts.google.com/o/oauth2/v2/auth',
				})
			if (path === '/api/auth/youtube/channel') return Response.json(channel)
			if (path === '/api/auth/youtube/confirm')
				return Response.json({ purpose: 'login', customToken: 'synthetic' })
			return new Response(null, { status: 204 })
		})
		const { signal, listeners } = tracked()
		await expect(runtime.start(signal)).resolves.toContain('accounts.google')
		await expect(runtime.channel(signal)).resolves.toEqual(channel)
		await expect(runtime.confirm(reference, signal)).resolves.toEqual({
			purpose: 'login',
		})
		expect(listeners.size).toBe(0)
	})

	it('confirms a support request without leaving listeners', async () => {
		const runtime = newRuntime(async () =>
			Response.json({ purpose: 'support', requestRef: reference }),
		)
		const { signal, listeners } = tracked()
		await expect(
			runtime.confirm(reference, signal, 'support'),
		).resolves.toEqual({ purpose: 'support', requestRef: reference })
		expect(listeners.size).toBe(0)
	})

	it('stops a support confirmation when a newer confirmation starts', async () => {
		const { request, signals } = pending()
		const runtime = newRuntime(request)
		const { signal, listeners } = tracked()
		const older = runtime.confirm(reference, signal, 'support')
		const rejected = expect(older).rejects.toMatchObject({
			code: 'TEMPORARY_UNAVAILABLE',
		})
		await settle()
		const leaving = new AbortController()
		const newer = runtime.confirm(reference, leaving.signal, 'support')
		await rejected
		expect(signals[0].aborted).toBe(true)
		expect(signal.aborted).toBe(false)
		expect(listeners.size).toBe(0)
		leaving.abort()
		await expect(newer).rejects.toBeTruthy()
	})

	it('tells a login timeout apart from leaving the page', async () => {
		const expire = timeouts()
		const { request, signals } = pending()
		const runtime = newRuntime(request)
		const slow = runtime.start(new AbortController().signal)
		await settle()
		expire(20_000)
		await expect(slow).rejects.toBeInstanceOf(ResponseTimeoutError)
		expect(signals[0].reason).toMatchObject({ name: 'TimeoutError' })

		const page = tracked()
		const left = runtime.start(page.signal)
		await settle()
		page.controller.abort()
		const error = await left.catch((reason: unknown) => reason)
		expect(error).toMatchObject({ code: 'TEMPORARY_UNAVAILABLE' })
		expect(error).not.toBeInstanceOf(ResponseTimeoutError)
		expect(signals[1].reason).toMatchObject({ name: 'AbortError' })
		expect(page.listeners.size).toBe(0)
	})

	it('loads the records, and stops on a timeout or on leaving the page', async () => {
		const expire = timeouts()
		const page = tracked()
		const load = (request: typeof fetch) =>
			createLoader(sessionFixture('synthetic'), request)(
				'synthetic',
				page.signal,
				false,
				false,
			)
		await expect(load(async () => Response.json(available))).resolves.toEqual(
			available,
		)
		expect(page.listeners.size).toBe(0)

		const { request, signals } = pending()
		const slow = load(request)
		await settle()
		expire(10_000)
		await expect(slow).rejects.toMatchObject({ code: 'TEMPORARY_UNAVAILABLE' })
		expect(page.listeners.size).toBe(0)
		const left = load(request)
		await settle()
		page.controller.abort()
		await expect(left).rejects.toMatchObject({ code: 'TEMPORARY_UNAVAILABLE' })
		expect(signals.map((signal) => signal.reason.name)).toEqual([
			'TimeoutError',
			'AbortError',
		])
	})

	it('checks the maintenance status, and stops on a timeout or on leaving the page', async () => {
		const expire = timeouts()
		const normal = new MaintenanceMonitor(async () =>
			Response.json({ maintenanceEnabled: false }),
		)
		normal.mount()
		normal.setRouteActive(true)
		await vi.waitFor(() => expect(normal.getSnapshot().phase).toBe('normal'))

		const { request, signals } = pending()
		const slow = new MaintenanceMonitor(request)
		const unmount = slow.mount()
		slow.setRouteActive(true)
		await settle()
		expire(8000)
		await vi.waitFor(() => expect(slow.getSnapshot().phase).toBe('unknown'))
		void slow.check()
		await settle()
		unmount()
		expect(signals.map((signal) => signal.reason.name)).toEqual([
			'TimeoutError',
			'AbortError',
		])
	})
})
