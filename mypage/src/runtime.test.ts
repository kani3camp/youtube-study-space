import { afterEach, describe, expect, it, vi } from 'vitest'
import fixture from '../../docs/mypage/fixtures/available.json'
import { RequestError } from './features/mypage/memory'
import { AnalyticsGate, ConsentStore, consentKey } from './privacy'
import { BrowserRuntime, type BrowserSession } from './runtime'

function sessionFixture() {
	let uid: string | null = null
	const listeners = new Set<(uid: string | null) => void>()
	const setUID = (next: string | null) => {
		uid = next
		for (const listener of listeners) listener(next)
	}
	const session: BrowserSession = {
		currentUID: () => uid,
		idToken: async (wanted) => {
			if (uid !== wanted) throw new RequestError(401, 'AUTH_REQUIRED')
			return 'synthetic-id'
		},
		appCheck: async () => 'synthetic-app',
		subscribe: (listener) => {
			listeners.add(listener)
			listener(uid)
			return () => {
				listeners.delete(listener)
			}
		},
		recheck: vi.fn(async () => uid),
		signIn: vi.fn(async () => {
			setUID('synthetic')
			return 'synthetic'
		}),
		signOut: vi.fn(async () => setUID(null)),
	}
	return { session, setUID }
}
function browserFixture() {
	const windowTarget = new EventTarget()
	const documentTarget = Object.assign(new EventTarget(), {
		visibilityState: 'visible',
	})
	vi.stubGlobal('window', windowTarget)
	vi.stubGlobal('document', documentTarget)
	return { windowTarget, documentTarget }
}
async function settle() {
	for (let i = 0; i < 12; i++) await Promise.resolve()
}

afterEach(() => {
	vi.useRealTimers()
	vi.unstubAllGlobals()
})

describe('browser authentication runtime', () => {
	it('signs out a late normal OAuth sign-in completed after maintenance activation', async () => {
		const { session, setUID } = sessionFixture()
		let finishSignIn: () => void = () => {}
		session.signIn = vi.fn(
			async () =>
				new Promise<string>((resolve) => {
					finishSignIn = () => {
						setUID('synthetic')
						resolve('synthetic')
					}
				}),
		)
		const request = vi.fn<typeof fetch>(async (path) =>
			path === '/api/auth/youtube/confirm'
				? Response.json({ purpose: 'login', customToken: 'synthetic-custom' })
				: new Response(null, { status: 204 }),
		)
		const runtime = new BrowserRuntime(
			session,
			{ privacy: 'p1', terms: 't1' },
			request,
		)
		const done = runtime.confirm('a'.repeat(64), new AbortController().signal)
		await settle()
		runtime.maintenance.markActive()
		finishSignIn()
		await expect(done).rejects.toMatchObject({ code: 'MAINTENANCE_ACTIVE' })
		expect(session.signOut).toHaveBeenCalledOnce()
		expect(session.currentUID()).toBeNull()
		expect(request.mock.calls.map(([path]) => path)).toEqual([
			'/api/auth/youtube/confirm',
		])
	})

	it('checks the unknown service status again when the connection returns', async () => {
		const { windowTarget } = browserFixture()
		const request = vi
			.fn<typeof fetch>()
			.mockRejectedValueOnce(new TypeError('offline'))
			.mockImplementation(async () =>
				Response.json({ maintenanceEnabled: false }),
			)
		const runtime = new BrowserRuntime(
			sessionFixture().session,
			{ privacy: 'p1', terms: 't1' },
			request,
		)
		const dispose = runtime.mountMaintenance()
		runtime.maintenance.setRouteActive(true)
		await settle()
		expect(runtime.maintenance.getSnapshot().phase).toBe('unknown')
		windowTarget.dispatchEvent(new Event('online'))
		await settle()
		expect(runtime.maintenance.getSnapshot().phase).toBe('normal')
		windowTarget.dispatchEvent(new Event('online'))
		await settle()
		expect(request).toHaveBeenCalledTimes(2)
		dispose()
	})

	it('turns a maintenance API response into immediate private-memory clearing', async () => {
		const { session, setUID } = sessionFixture()
		setUID('synthetic')
		const runtime = new BrowserRuntime(
			session,
			{ privacy: 'p1', terms: 't1' },
			async () =>
				Response.json(
					{
						error: {
							code: 'MAINTENANCE_ACTIVE',
							message: 'request rejected',
							requestId: 'synthetic',
						},
					},
					{ status: 503 },
				),
		)
		await expect(
			runtime.start(new AbortController().signal),
		).rejects.toMatchObject({
			code: 'MAINTENANCE_ACTIVE',
		})
		expect(runtime.memory.getSnapshot()).toMatchObject({
			phase: 'maintenance',
			data: null,
			error: 'MAINTENANCE_ACTIVE',
		})
		expect(runtime.maintenance.getSnapshot().phase).toBe('active')
		runtime.memory.dispose()
	})
	it('restores auth on a public route without overview reads and honors network events', async () => {
		vi.useFakeTimers()
		const { windowTarget } = browserFixture()
		vi.stubGlobal('navigator', { onLine: false })
		const { session, setUID } = sessionFixture()
		setUID('synthetic')
		const request = vi.fn<typeof fetch>(async (path) =>
			path === '/api/mypage'
				? Response.json(fixture)
				: new Response(null, { status: 204 }),
		)
		const runtime = new BrowserRuntime(
			session,
			{ privacy: 'p1', terms: 't1' },
			request,
		)
		runtime.memory.setRouteActive(false)
		const dispose = runtime.mount()
		await settle()
		expect(runtime.memory.getSnapshot().phase).toBe('authenticated')
		expect(request.mock.calls.map(([path]) => path)).toEqual([
			'/api/auth/session/complete',
		])
		runtime.memory.setRouteActive(true)
		await vi.advanceTimersByTimeAsync(600_000)
		expect(request).toHaveBeenCalledTimes(1)
		vi.stubGlobal('navigator', { onLine: true })
		windowTarget.dispatchEvent(new Event('online'))
		await settle()
		expect(request.mock.calls.map(([path]) => path)).toEqual([
			'/api/auth/session/complete',
			'/api/mypage',
			'/api/mypage/month',
		])
		vi.stubGlobal('navigator', { onLine: false })
		windowTarget.dispatchEvent(new Event('offline'))
		await vi.advanceTimersByTimeAsync(600_000)
		expect(request).toHaveBeenCalledTimes(3)
		dispose()
		vi.stubGlobal('navigator', { onLine: true })
		windowTarget.dispatchEvent(new Event('online'))
		await vi.advanceTimersByTimeAsync(600_000)
		expect(request).toHaveBeenCalledTimes(3)
	})

	it.each([false, true])(
		'channel confirmation during root mount rejects only an actual identity change (%s)',
		async (changeIdentity) => {
			browserFixture()
			const { session, setUID } = sessionFixture()
			let release: (response: Response) => void = () => {}
			const runtime = new BrowserRuntime(
				session,
				{ privacy: 'p1', terms: 't1' },
				async () =>
					new Promise<Response>((resolve) => {
						release = resolve
					}),
			)
			// コールバックから全画面遷移した場合、Reactの子effectは、ルートeffectが
			// 初期認証状態を購読する前にチャンネルメタデータを要求する。
			const done = runtime.channel(new AbortController().signal)
			await settle()
			const dispose = runtime.mount()
			if (changeIdentity) setUID('synthetic-new-identity')
			release(
				Response.json({
					purpose: 'login',
					displayName: 'Synthetic channel',
					handle: null,
					avatarUrl: null,
					confirmationRef: 'a'.repeat(64),
				}),
			)
			if (changeIdentity)
				await expect(done).rejects.toMatchObject({ code: 'AUTH_REQUIRED' })
			else await expect(done).resolves.toMatchObject({ purpose: 'login' })
			dispose()
		},
	)
	it('calls a fetch dependency without assigning the runtime as its receiver', async () => {
		const { session } = sessionFixture()
		const request: typeof fetch = async function (this: unknown, path, init) {
			if (this !== undefined) throw new TypeError('Invalid fetch receiver')
			expect(path).toBe('/api/auth/youtube/start')
			expect(init?.method).toBe('POST')
			return Response.json({
				authorizationUrl:
					'https://accounts.google.com/o/oauth2/v2/auth?state=synthetic',
			})
		}
		const runtime = new BrowserRuntime(
			session,
			{ privacy: 'p1', terms: 't1' },
			request,
		)
		await expect(runtime.start(new AbortController().signal)).resolves.toBe(
			'https://accounts.google.com/o/oauth2/v2/auth?state=synthetic',
		)
		runtime.memory.dispose()
	})
	it.each(['login', 'support'])(
		'delayed %s channel metadata respects a restriction epoch while support proof remains available',
		async (purpose) => {
			const { session } = sessionFixture()
			let release: (response: Response) => void = () => {}
			const runtime = new BrowserRuntime(
				session,
				{ privacy: 'p1', terms: 't1' },
				vi.fn<typeof fetch>(
					async () =>
						new Promise<Response>((resolve) => {
							release = resolve
						}),
				),
			)
			const done = runtime.channel(new AbortController().signal)
			await settle()
			runtime.memory.restrict('DATA_DELETION_IN_PROGRESS')
			release(
				Response.json({
					purpose,
					...(purpose === 'support' ? { supportPurpose: 'delete' } : {}),
					displayName: 'synthetic-late-channel',
					handle: null,
					avatarUrl: null,
					confirmationRef: 'a'.repeat(64),
				}),
			)
			if (purpose === 'login')
				await expect(done).rejects.toMatchObject({
					status: 403,
					code: 'DATA_DELETION_IN_PROGRESS',
				})
			else await expect(done).resolves.toMatchObject({ purpose: 'support' })
			expect(runtime.memory.getSnapshot().data).toBeNull()
			runtime.memory.dispose()
		},
	)
	it('consent changes and cross-tab withdrawal neither reopen restriction nor store private data or send it to analytics', async () => {
		browserFixture()
		const { session, setUID } = sessionFixture()
		setUID('synthetic-private-uid')
		const values = new Map<string, string>()
		const consent = new ConsentStore({
			getItem: (key) => values.get(key) ?? null,
			setItem: (key, value) => {
				values.set(key, value)
			},
			removeItem: (key) => {
				values.delete(key)
			},
		})
		const port = { start: vi.fn(), stop: vi.fn(), send: vi.fn() }
		const gate = new AnalyticsGate(consent, port)
		const stopAnalytics = gate.mount()
		const request = vi.fn<typeof fetch>(async () =>
			Response.json(
				{
					error: {
						code: 'SERVICE_ACCESS_RESTRICTED',
						message: 'synthetic-private-data',
					},
				},
				{ status: 403 },
			),
		)
		const runtime = new BrowserRuntime(
			session,
			{ privacy: 'p1', terms: 't1' },
			request,
		)
		const dispose = runtime.mount()
		await vi.waitFor(() =>
			expect(runtime.memory.getSnapshot().phase).toBe('restricted'),
		)
		const denied = runtime.memory.getSnapshot()
		gate.page('/mypage?uid=synthetic-private-uid#synthetic-private-data')
		expect(port.send).not.toHaveBeenCalled()
		consent.set('granted')
		gate.page('/mypage?uid=synthetic-private-uid#synthetic-private-data')
		values.set(consentKey, 'denied')
		consent.reload()
		gate.page('/contact?channel=synthetic-private-uid')
		await runtime.memory.refresh(true)
		expect(runtime.memory.getSnapshot()).toBe(denied)
		expect(request).toHaveBeenCalledTimes(1)
		expect([...values]).toEqual([[consentKey, 'denied']])
		expect(port.send.mock.calls).toEqual([
			[
				{
					name: 'page_view',
					page: { page_path: '/mypage', page_title: 'マイページ' },
				},
			],
		])
		expect(port.stop).toHaveBeenCalledTimes(1)
		stopAnalytics()
		dispose()
	})
	it.each(['SERVICE_ACCESS_RESTRICTED', 'DATA_DELETION_IN_PROGRESS'])(
		'keeps an old Firebase session restricted after %s without data reads, automatic retries or bfcache revival',
		async (code) => {
			vi.useFakeTimers()
			const { windowTarget, documentTarget } = browserFixture()
			const { session, setUID } = sessionFixture()
			setUID('synthetic-old-session')
			const request = vi.fn<typeof fetch>(async () =>
				Response.json({ error: { code } }, { status: 403 }),
			)
			const runtime = new BrowserRuntime(
				session,
				{ privacy: 'p1', terms: 't1' },
				request,
			)
			const dispose = runtime.mount()
			await vi.advanceTimersByTimeAsync(0)
			expect(request.mock.calls.map(([path]) => path)).toEqual([
				'/api/auth/session/complete',
			])
			expect(runtime.memory.getSnapshot()).toMatchObject({
				phase: 'restricted',
				data: null,
				error: code,
			})
			windowTarget.dispatchEvent(new Event('pagehide'))
			windowTarget.dispatchEvent(new Event('pageshow'))
			documentTarget.visibilityState = 'hidden'
			documentTarget.dispatchEvent(new Event('visibilitychange'))
			documentTarget.visibilityState = 'visible'
			documentTarget.dispatchEvent(new Event('visibilitychange'))
			await runtime.memory.refresh(true)
			await vi.advanceTimersByTimeAsync(600_000)
			expect(request).toHaveBeenCalledTimes(1)
			expect(session.signOut).not.toHaveBeenCalled()
			expect(runtime.memory.getSnapshot().phase).toBe('restricted')
			await runtime.memory.logout()
			expect(session.signOut).toHaveBeenCalledTimes(1)
			expect(runtime.memory.getSnapshot().phase).toBe('anonymous')
			dispose()
		},
	)
	it('allows fresh normal login after a restriction and rechecks completion before restoring work', async () => {
		browserFixture()
		const { session, setUID } = sessionFixture()
		setUID('synthetic')
		let restricted = true
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/auth/youtube/confirm')
				return Response.json({
					purpose: 'login',
					customToken: 'synthetic-custom',
				})
			if (path === '/api/auth/session/complete')
				return restricted
					? Response.json(
							{ error: { code: 'SERVICE_ACCESS_RESTRICTED' } },
							{ status: 403 },
						)
					: new Response(null, { status: 204 })
			return Response.json(fixture)
		})
		const runtime = new BrowserRuntime(
			session,
			{ privacy: 'p1', terms: 't1' },
			request,
		)
		const dispose = runtime.mount()
		await vi.waitFor(() =>
			expect(runtime.memory.getSnapshot().phase).toBe('restricted'),
		)
		restricted = false
		await runtime.confirm('a'.repeat(64), new AbortController().signal)
		await vi.waitFor(() =>
			expect(runtime.memory.getSnapshot().data?.current.data?.workName).toBe(
				'読書',
			),
		)
		expect(runtime.memory.getSnapshot().phase).toBe('authenticated')
		expect(request.mock.calls.map(([path]) => path)).toEqual([
			'/api/auth/session/complete',
			'/api/auth/youtube/confirm',
			'/api/auth/session/complete',
			'/api/mypage',
			'/api/mypage/month',
		])
		dispose()
	})
	it('mints once, signs in once and retries only transient session completion', async () => {
		vi.useFakeTimers()
		const { session } = sessionFixture()
		let complete = 0
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/auth/youtube/confirm')
				return Response.json({
					purpose: 'login',
					customToken: 'synthetic-custom',
				})
			if (path === '/api/auth/session/complete') {
				complete++
				return complete < 3
					? Response.json(
							{ error: { code: 'TEMPORARY_UNAVAILABLE' } },
							{ status: 503 },
						)
					: new Response(null, { status: 204 })
			}
			return Response.json(fixture)
		})
		const runtime = new BrowserRuntime(
			session,
			{ privacy: 'p1', terms: 't1' },
			request,
		)
		const done = runtime.confirm('a'.repeat(64), new AbortController().signal)
		await vi.runAllTimersAsync()
		await done
		expect(
			request.mock.calls.filter(
				(call) => call[0] === '/api/auth/youtube/confirm',
			),
		).toHaveLength(1)
		expect(session.signIn).toHaveBeenCalledExactlyOnceWith('synthetic-custom')
		expect(complete).toBe(3)
		expect(session.signOut).not.toHaveBeenCalled()
		expect(JSON.stringify(runtime.memory.getSnapshot())).not.toContain(
			'synthetic-custom',
		)
		runtime.memory.dispose()
	})
	it('signs out on missing WebAccount, preserves signout failure and allows retry', async () => {
		const { session } = sessionFixture()
		const signOut = vi
			.fn()
			.mockRejectedValueOnce(new Error('synthetic failure'))
			.mockResolvedValueOnce(undefined)
		session.signOut = signOut
		const request = vi.fn<typeof fetch>(async (path) =>
			path === '/api/auth/youtube/confirm'
				? Response.json({ purpose: 'login', customToken: 'synthetic-custom' })
				: Response.json(
						{ error: { code: 'WEB_ACCOUNT_REQUIRED' } },
						{ status: 409 },
					),
		)
		const runtime = new BrowserRuntime(
			session,
			{ privacy: 'p1', terms: 't1' },
			request,
		)
		await expect(
			runtime.confirm('a'.repeat(64), new AbortController().signal),
		).rejects.toMatchObject({ code: 'WEB_ACCOUNT_REQUIRED' })
		expect(
			request.mock.calls.filter(
				(call) => call[0] === '/api/auth/session/complete',
			),
		).toHaveLength(1)
		expect(runtime.memory.getSnapshot().error).toBe('LOGOUT_FAILED')
		expect(runtime.memory.getSnapshot().data).toBeNull()
		await runtime.memory.logout()
		expect(runtime.memory.getSnapshot().phase).toBe('anonymous')
		expect(signOut).toHaveBeenCalledTimes(2)
	})
	it.each([401, 204])(
		'same-uid logout/relogin makes a delayed completion %i obsolete',
		async (status) => {
			vi.stubGlobal('window', new EventTarget())
			vi.stubGlobal(
				'document',
				Object.assign(new EventTarget(), { visibilityState: 'visible' }),
			)
			const { session, setUID } = sessionFixture()
			let resolve: (value: Response) => void = () => {}
			const pending = new Promise<Response>((yes) => {
				resolve = yes
			})
			let completions = 0
			const request = vi.fn<typeof fetch>(async (path) => {
				if (path === '/api/auth/youtube/confirm')
					return Response.json({
						purpose: 'login',
						customToken: 'synthetic-custom',
					})
				if (path === '/api/auth/session/complete')
					return ++completions === 1
						? pending
						: new Response(null, { status: 204 })
				return Response.json(fixture)
			})
			const runtime = new BrowserRuntime(
				session,
				{ privacy: 'p1', terms: 't1' },
				request,
			)
			const dispose = runtime.mount()
			const done = runtime.confirm('a'.repeat(64), new AbortController().signal)
			await settle()
			expect(completions).toBe(1)
			setUID(null)
			setUID('synthetic')
			resolve(
				status === 204
					? new Response(null, { status: 204 })
					: Response.json({ error: { code: 'AUTH_REQUIRED' } }, { status }),
			)
			await expect(done).rejects.toMatchObject({ code: 'AUTH_REQUIRED' })
			await settle()
			expect(session.signOut).not.toHaveBeenCalled()
			expect(session.currentUID()).toBe('synthetic')
			expect(completions).toBe(2)
			expect(runtime.memory.getSnapshot().phase).toBe('authenticated')
			dispose()
		},
	)
	it('pagehide requires a fresh session check even when the restored UID is unchanged', async () => {
		const { windowTarget } = browserFixture()
		const { session, setUID } = sessionFixture()
		setUID('synthetic')
		const releases: Array<(response: Response) => void> = []
		const request = vi.fn<typeof fetch>(async (path) =>
			path === '/api/auth/session/complete'
				? new Promise<Response>((resolve) => {
						releases.push(resolve)
					})
				: Response.json(fixture),
		)
		const runtime = new BrowserRuntime(
			session,
			{ privacy: 'p1', terms: 't1' },
			request,
		)
		const dispose = runtime.mount()
		try {
			await settle()
			windowTarget.dispatchEvent(new Event('pagehide'))
			windowTarget.dispatchEvent(new Event('pageshow'))
			await settle()
			expect(request.mock.calls.map(([path]) => path)).toEqual([
				'/api/auth/session/complete',
				'/api/auth/session/complete',
			])
			releases[0]?.(new Response(null, { status: 204 }))
			await settle()
			expect(runtime.memory.getSnapshot().data).toBeNull()
			expect(
				request.mock.calls.filter(([path]) => path === '/api/mypage'),
			).toHaveLength(0)
			releases[1]?.(new Response(null, { status: 204 }))
			await settle()
			await vi.waitFor(() =>
				expect(runtime.memory.getSnapshot().data).not.toBeNull(),
			)
			expect(
				request.mock.calls.filter(([path]) => path === '/api/mypage'),
			).toHaveLength(1)
		} finally {
			dispose()
		}
	})

	it('keeps a maintenance-gated route bootstrapping until the initial auth observer fires', async () => {
		browserFixture()
		let uid: string | null = null
		let reportInitial: (uid: string | null) => void = () => {}
		const session: BrowserSession = {
			currentUID: () => uid,
			idToken: async () => 'synthetic-id',
			appCheck: async () => 'synthetic-app',
			subscribe: (listener) => {
				reportInitial = listener
				return () => {}
			},
			recheck: async () => uid,
			signIn: async () => uid ?? '',
			signOut: vi.fn(async () => {
				uid = null
			}),
		}
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/public/mypage-status')
				return Response.json({ maintenanceEnabled: false })
			if (path === '/api/auth/session/complete')
				return new Response(null, { status: 204 })
			return Response.json(fixture)
		})
		const runtime = new BrowserRuntime(
			session,
			{ privacy: 'p1', terms: 't1' },
			request,
		)
		const disposeMaintenance = runtime.mountMaintenance()
		runtime.maintenance.setRouteActive(true)
		await settle()
		expect(runtime.maintenance.getSnapshot().phase).toBe('normal')
		request.mockClear()
		const dispose = runtime.mountSession()
		runtime.resumeAfterMaintenance()
		expect(runtime.memory.getSnapshot().phase).toBe('bootstrapping')
		expect(request).not.toHaveBeenCalled()

		uid = 'persisted-synthetic'
		reportInitial(uid)
		await settle()
		expect(request.mock.calls.map(([path]) => path)).toEqual([
			'/api/auth/session/complete',
			'/api/mypage',
		])
		expect(runtime.memory.getSnapshot().phase).toBe('authenticated')
		expect(session.signOut).not.toHaveBeenCalled()
		dispose()
		disposeMaintenance()
	})
	describe('保存済みセッションの確認が一時的に失敗したとき', () => {
		const completePath = '/api/auth/session/complete'
		const temporary = () =>
			Response.json(
				{ error: { code: 'TEMPORARY_UNAVAILABLE' } },
				{ status: 503 },
			)
		function restoring(complete: () => Response | Promise<Response>) {
			vi.useFakeTimers()
			const { windowTarget, documentTarget } = browserFixture()
			vi.stubGlobal('navigator', { onLine: true })
			const { session, setUID } = sessionFixture()
			setUID('synthetic')
			const request = vi.fn<typeof fetch>(async (path) =>
				path === completePath
					? complete()
					: path === '/api/public/mypage-status'
						? Response.json({ maintenanceEnabled: false })
						: Response.json(fixture),
			)
			const runtime = new BrowserRuntime(
				session,
				{ privacy: 'p1', terms: 't1' },
				request,
			)
			const completions = () =>
				request.mock.calls.filter(([path]) => path === completePath).length
			return {
				session,
				setUID,
				runtime,
				request,
				completions,
				windowTarget,
				documentTarget,
				dispose: runtime.mount(),
			}
		}
		const held = {
			phase: 'bootstrapping',
			data: null,
			busy: false,
			error: 'SESSION_UNCONFIRMED',
		}

		it.each([
			{ failure: '5xx', complete: temporary },
			{
				failure: '通信の失敗',
				complete: () => Promise.reject(new TypeError('synthetic offline')),
			},
			{
				failure: '回数制限',
				complete: () =>
					Response.json({ error: { code: 'RATE_LIMITED' } }, { status: 429 }),
			},
			{
				failure: 'App Check の取得失敗',
				complete: () =>
					Response.json(
						{ error: { code: 'APP_CHECK_REQUIRED' } },
						{ status: 403 },
					),
			},
		])(
			'$failure ではログアウトせず、個人データを出さないまま、自動の再試行を上限で止める',
			async ({ complete }) => {
				const t = restoring(complete)
				await vi.advanceTimersByTimeAsync(5_000)
				expect(t.runtime.memory.getSnapshot()).toMatchObject(held)
				const initial = t.completions()
				expect(initial).toBeLessThanOrEqual(3)
				await vi.advanceTimersByTimeAsync(24 * 60 * 60_000)
				expect(t.completions()).toBe(initial + 4)
				expect(t.session.signOut).not.toHaveBeenCalled()
				expect(t.session.currentUID()).toBe('synthetic')
				expect(t.runtime.memory.getSnapshot()).toMatchObject(held)
				expect(
					t.request.mock.calls.every(([path]) => path === completePath),
				).toBe(true)
				t.dispose()
			},
		)

		it('自動の再試行の間隔を広げ、確認できたら個人データを取得する', async () => {
			let available = false
			const t = restoring(() =>
				available ? new Response(null, { status: 204 }) : temporary(),
			)
			await vi.advanceTimersByTimeAsync(1_500)
			expect(t.completions()).toBe(3)
			await vi.advanceTimersByTimeAsync(9_999)
			expect(t.completions()).toBe(3)
			await vi.advanceTimersByTimeAsync(1)
			expect(t.completions()).toBe(4)
			await vi.advanceTimersByTimeAsync(29_999)
			expect(t.completions()).toBe(4)
			available = true
			await vi.advanceTimersByTimeAsync(1)
			expect(t.completions()).toBe(5)
			expect(t.runtime.memory.getSnapshot()).toMatchObject({
				phase: 'authenticated',
				error: null,
			})
			expect(t.runtime.memory.getSnapshot().data).not.toBeNull()
			await vi.advanceTimersByTimeAsync(4 * 60_000)
			expect(t.completions()).toBe(5)
			t.dispose()
		})

		it('端末の時計が戻っても、タブに戻った後の自動の再試行は元の間隔で行う', async () => {
			const t = restoring(() => temporary())
			await vi.advanceTimersByTimeAsync(1_500)
			expect(t.completions()).toBe(3)
			vi.setSystemTime(Date.now() - 60 * 60_000)
			for (const state of ['hidden', 'visible']) {
				t.documentTarget.visibilityState = state
				t.documentTarget.dispatchEvent(new Event('visibilitychange'))
			}
			await vi.advanceTimersByTimeAsync(9_999)
			expect(t.completions()).toBe(3)
			await vi.advanceTimersByTimeAsync(1)
			expect(t.completions()).toBe(4)
			t.dispose()
		})

		it('端末の時計が戻っても、手動の再試行は待ち時間の長さだけで受け付ける', async () => {
			const t = restoring(() => temporary())
			await vi.advanceTimersByTimeAsync(5_000)
			expect(t.runtime.retrySession()).toBe(true)
			await settle()
			const before = t.completions()
			vi.setSystemTime(Date.now() - 60 * 60_000)
			expect(t.runtime.retrySession()).toBe(false)
			await vi.advanceTimersByTimeAsync(2_000)
			expect(t.runtime.retrySession()).toBe(true)
			await settle()
			expect(t.completions()).toBe(before + 1)
			t.dispose()
		})

		it('手動の再試行は1回だけ確認し、確認中と直後の連打では通信を増やさない', async () => {
			let release: (response: Response) => void = () => {}
			let hold = false
			const t = restoring(() =>
				hold
					? new Promise<Response>((resolve) => {
							release = resolve
						})
					: temporary(),
			)
			await vi.advanceTimersByTimeAsync(5_000)
			hold = true
			t.runtime.retrySession()
			t.runtime.retrySession()
			await settle()
			expect(t.completions()).toBe(4)
			expect(t.runtime.memory.getSnapshot()).toMatchObject({
				...held,
				busy: true,
			})
			hold = false
			release(temporary())
			await settle()
			expect(t.runtime.memory.getSnapshot()).toMatchObject(held)
			expect(t.runtime.retrySession()).toBe(false)
			await settle()
			expect(t.completions()).toBe(4)
			await vi.advanceTimersByTimeAsync(2_000)
			expect(t.runtime.retrySession()).toBe(true)
			await settle()
			expect(t.completions()).toBe(5)
			t.dispose()
		})

		it('App Check が拒否されたら、トークンを取り直して確認する', async () => {
			let rejections = 1
			const t = restoring(() =>
				rejections-- > 0
					? Response.json(
							{ error: { code: 'APP_CHECK_REQUIRED' } },
							{ status: 403 },
						)
					: new Response(null, { status: 204 }),
			)
			const appCheck = vi.spyOn(t.session, 'appCheck')
			await vi.advanceTimersByTimeAsync(5_000)
			expect(t.completions()).toBe(2)
			expect(appCheck.mock.calls.map(([force]) => force)).toContain(true)
			expect(t.runtime.memory.getSnapshot().phase).toBe('authenticated')
			t.dispose()
		})

		it('サーバーの Retry-After より早くは、手動でも自動でも確認しない', async () => {
			const t = restoring(() =>
				Response.json(
					{ error: { code: 'RATE_LIMITED' } },
					{ status: 429, headers: { 'Retry-After': '90' } },
				),
			)
			await settle()
			expect(t.completions()).toBe(1)
			await vi.advanceTimersByTimeAsync(89_999)
			t.runtime.retrySession()
			await settle()
			expect(t.completions()).toBe(1)
			await vi.advanceTimersByTimeAsync(1)
			expect(t.completions()).toBe(2)
			t.dispose()
		})

		it('画面が隠れている間とオフラインの間は、自動の再試行を進めない', async () => {
			const t = restoring(temporary)
			await vi.advanceTimersByTimeAsync(1_500)
			expect(t.completions()).toBe(3)
			t.documentTarget.visibilityState = 'hidden'
			t.documentTarget.dispatchEvent(new Event('visibilitychange'))
			await vi.advanceTimersByTimeAsync(600_000)
			expect(t.completions()).toBe(3)
			vi.stubGlobal('navigator', { onLine: false })
			t.windowTarget.dispatchEvent(new Event('offline'))
			t.documentTarget.visibilityState = 'visible'
			t.documentTarget.dispatchEvent(new Event('visibilitychange'))
			await vi.advanceTimersByTimeAsync(600_000)
			expect(t.completions()).toBe(3)
			vi.stubGlobal('navigator', { onLine: true })
			t.windowTarget.dispatchEvent(new Event('online'))
			await vi.advanceTimersByTimeAsync(0)
			expect(t.completions()).toBe(4)
			t.dispose()
		})

		it.each([
			{ code: 'WEB_ACCOUNT_REQUIRED', status: 409 },
			{ code: 'PRIVACY_RECONSENT_REQUIRED', status: 403 },
			{ code: 'AUTH_REQUIRED', status: 401 },
		])(
			'再試行で $code が返ったら、理由を残してログアウトする',
			async ({ code, status }) => {
				let rejected = false
				const t = restoring(() =>
					rejected
						? Response.json({ error: { code } }, { status })
						: temporary(),
				)
				await vi.advanceTimersByTimeAsync(5_000)
				expect(t.session.signOut).not.toHaveBeenCalled()
				rejected = true
				t.runtime.retrySession()
				await vi.advanceTimersByTimeAsync(0)
				expect(t.session.signOut).toHaveBeenCalledOnce()
				expect(t.runtime.memory.getSnapshot()).toMatchObject({
					phase: 'anonymous',
					data: null,
					error: code,
				})
				const count = t.completions()
				await vi.advanceTimersByTimeAsync(600_000)
				expect(t.completions()).toBe(count)
				t.dispose()
			},
		)

		it('確認できないままログアウトに失敗しても、再試行がその案内を上書きしない', async () => {
			const t = restoring(temporary)
			t.session.signOut = vi.fn(async () => {
				throw new Error('synthetic failure')
			})
			await vi.advanceTimersByTimeAsync(5_000)
			const count = t.completions()
			await t.runtime.memory.logout()
			await vi.advanceTimersByTimeAsync(600_000)
			expect(t.completions()).toBe(count)
			expect(t.runtime.memory.getSnapshot()).toMatchObject({
				phase: 'anonymous',
				data: null,
				error: 'LOGOUT_FAILED',
			})
			t.dispose()
		})

		const rateLimited = () =>
			Response.json(
				{ error: { code: 'RATE_LIMITED' } },
				{ status: 429, headers: { 'Retry-After': '90' } },
			)
		type Restoring = ReturnType<typeof restoring>
		const returning = {
			'ブラウザの「戻る」': async (t: Restoring) => {
				t.windowTarget.dispatchEvent(new Event('pagehide'))
				expect(t.runtime.memory.getSnapshot()).toMatchObject({
					data: null,
					error: null,
				})
				t.windowTarget.dispatchEvent(new Event('pageshow'))
				await settle()
			},
			保護ルートへの入り直し: async (t: Restoring) => {
				t.runtime.maintenance.setRouteActive(false)
				t.runtime.maintenance.setRouteActive(true)
				await settle()
				t.runtime.resumeAfterMaintenance()
				await settle()
			},
		}

		it.each(Object.entries(returning))(
			'%sで同じログインのまま復帰しても、Retry-After の期限を縮めない',
			async (_, comeBack) => {
				const t = restoring(rateLimited)
				await settle()
				expect(t.completions()).toBe(1)
				await vi.advanceTimersByTimeAsync(30_000)
				for (let i = 0; i < 3; i++) await comeBack(t)
				await vi.advanceTimersByTimeAsync(59_999)
				expect(t.runtime.retrySession()).toBe(false)
				expect(t.completions()).toBe(1)
				expect(t.runtime.memory.getSnapshot()).toMatchObject(held)
				await vi.advanceTimersByTimeAsync(1)
				expect(t.completions()).toBe(2)
				t.dispose()
			},
		)

		it.each(Object.entries(returning))(
			'%sで復帰しても、自動の再試行の回数を数え直さない',
			async (_, comeBack) => {
				const t = restoring(temporary)
				await vi.advanceTimersByTimeAsync(1_500)
				const initial = t.completions()
				for (const delay of [10_000, 30_000, 60_000, 120_000]) {
					await comeBack(t)
					await vi.advanceTimersByTimeAsync(delay)
				}
				expect(t.completions()).toBe(initial + 4)
				await comeBack(t)
				await vi.advanceTimersByTimeAsync(24 * 60 * 60_000)
				expect(t.completions()).toBe(initial + 4)
				expect(t.runtime.memory.getSnapshot()).toMatchObject(held)
				expect(t.runtime.retrySession()).toBe(true)
				await settle()
				expect(t.completions()).toBe(initial + 5)
				t.dispose()
			},
		)

		it('確認中に pagehide で中断された再試行も1回に数え、復帰した直後には送らない', async () => {
			let hang = false
			const t = restoring(() =>
				hang ? new Promise<Response>(() => {}) : temporary(),
			)
			await vi.advanceTimersByTimeAsync(1_500)
			hang = true
			await vi.advanceTimersByTimeAsync(10_000)
			expect(t.completions()).toBe(4)
			await returning['ブラウザの「戻る」'](t)
			await vi.advanceTimersByTimeAsync(29_999)
			expect(t.completions()).toBe(4)
			await vi.advanceTimersByTimeAsync(1)
			expect(t.completions()).toBe(5)
			t.dispose()
		})

		it('隠れている間に本人が変わったら、前の本人の待機期限を捨てて確認する', async () => {
			const t = restoring(rateLimited)
			await settle()
			expect(t.completions()).toBe(1)
			t.windowTarget.dispatchEvent(new Event('pagehide'))
			t.setUID('another')
			t.windowTarget.dispatchEvent(new Event('pageshow'))
			await settle()
			expect(t.completions()).toBe(2)
			t.dispose()
		})

		it.each([
			{
				result: '成功',
				respond: () => new Response(null, { status: 204 }),
			},
			{
				result: '利用制限',
				respond: () =>
					Response.json(
						{ error: { code: 'DATA_DELETION_IN_PROGRESS' } },
						{ status: 403 },
					),
			},
			{
				result: '失効',
				respond: () =>
					Response.json({ error: { code: 'AUTH_REQUIRED' } }, { status: 401 }),
			},
			{ result: '一時的な失敗', respond: temporary },
		])(
			'ログアウトに失敗した後で再試行の結果（$result）が届いても、その案内を上書きしない',
			async ({ respond }) => {
				let release: (response: Response) => void = () => {}
				let hold = false
				const t = restoring(() =>
					hold
						? new Promise<Response>((resolve) => {
								release = resolve
							})
						: temporary(),
				)
				t.session.signOut = vi.fn(async () => {
					throw new Error('synthetic failure')
				})
				await vi.advanceTimersByTimeAsync(5_000)
				hold = true
				expect(t.runtime.retrySession()).toBe(true)
				await settle()
				await t.runtime.memory.logout()
				const states: unknown[] = []
				t.runtime.memory.subscribe(() =>
					states.push(t.runtime.memory.getSnapshot()),
				)
				release(respond())
				await vi.advanceTimersByTimeAsync(600_000)
				expect(states).toEqual([])
				expect(t.session.signOut).toHaveBeenCalledOnce()
				expect(t.runtime.memory.getSnapshot()).toMatchObject({
					phase: 'anonymous',
					data: null,
					error: 'LOGOUT_FAILED',
				})
				t.dispose()
			},
		)

		it('pagehide と本人の切替では、前の本人の再試行を引き継がない', async () => {
			const t = restoring(temporary)
			await vi.advanceTimersByTimeAsync(5_000)
			t.windowTarget.dispatchEvent(new Event('pagehide'))
			expect(t.runtime.memory.getSnapshot().error).toBeNull()
			const count = t.completions()
			await vi.advanceTimersByTimeAsync(600_000)
			expect(t.completions()).toBe(count)
			t.setUID(null)
			t.windowTarget.dispatchEvent(new Event('pageshow'))
			await vi.advanceTimersByTimeAsync(600_000)
			expect(t.completions()).toBe(count)
			expect(t.runtime.memory.getSnapshot()).toMatchObject({
				phase: 'anonymous',
				error: null,
			})
			t.dispose()
		})
	})
	it('rejects unsupported channel purposes and never treats support proof as a login token', async () => {
		const { session } = sessionFixture()
		const runtime = new BrowserRuntime(
			session,
			{ privacy: 'p1', terms: 't1' },
			vi.fn<typeof fetch>(async (path) =>
				path === '/api/auth/youtube/channel'
					? Response.json({
							purpose: 'support',
							supportPurpose: 'login',
							displayName: 'Synthetic channel',
							handle: null,
							avatarUrl: null,
							confirmationRef: 'a'.repeat(64),
						})
					: Response.json({
							purpose: 'support',
							requestRef: 'b'.repeat(64),
							customToken: 'synthetic-invalid',
						}),
			),
		)
		await expect(
			runtime.channel(new AbortController().signal),
		).rejects.toMatchObject({ code: 'TEMPORARY_UNAVAILABLE' })
		await expect(
			runtime.confirm('a'.repeat(64), new AbortController().signal),
		).rejects.toMatchObject({ code: 'TEMPORARY_UNAVAILABLE' })
		expect(session.signIn).not.toHaveBeenCalled()
	})
	it('support proof returns only a reference and never signs in or completes a Firebase session', async () => {
		const { session, setUID } = sessionFixture()
		setUID('existing-synthetic')
		const request = vi.fn<typeof fetch>(async () =>
			Response.json({ purpose: 'support', requestRef: 'b'.repeat(64) }),
		)
		const runtime = new BrowserRuntime(
			session,
			{ privacy: 'p1', terms: 't1' },
			request,
		)
		await expect(
			runtime.confirm('a'.repeat(64), new AbortController().signal, 'support'),
		).resolves.toEqual({ purpose: 'support', requestRef: 'b'.repeat(64) })
		expect(request).toHaveBeenCalledTimes(1)
		expect(request.mock.calls[0]?.[0]).toBe('/api/auth/youtube/confirm')
		expect(
			new Headers(request.mock.calls[0]?.[1]?.headers).has('Authorization'),
		).toBe(false)
		expect(session.signIn).not.toHaveBeenCalled()
		expect(session.signOut).not.toHaveBeenCalled()
		expect(session.currentUID()).toBe('existing-synthetic')
	})
	it('support start sends only the opaque challenge with consent, never a browser purpose or target', async () => {
		const { session } = sessionFixture()
		const request = vi.fn<typeof fetch>(async () =>
			Response.json({
				authorizationUrl:
					'https://accounts.google.com/o/oauth2/v2/auth?state=synthetic',
			}),
		)
		const runtime = new BrowserRuntime(
			session,
			{ privacy: 'p1', terms: 't1' },
			request,
		)
		await runtime.start(new AbortController().signal, 'a'.repeat(64))
		expect(JSON.parse(String(request.mock.calls[0]?.[1]?.body))).toEqual({
			supportChallenge: 'a'.repeat(64),
			privacyPolicyVersion: 'p1',
			privacyAccepted: true,
			termsVersion: 't1',
			termsAccepted: true,
		})
		await expect(
			runtime.start(new AbortController().signal, ''),
		).rejects.toMatchObject({ code: 'SUPPORT_CHALLENGE_INVALID' })
		expect(request).toHaveBeenCalledTimes(1)
	})
	it.each([
		'https://example.invalid/o/oauth2/v2/auth',
		'https://accounts.google.com/login',
	])(
		'never redirects to a URL other than the Google authorization page: %s',
		async (authorizationUrl) => {
			const { session } = sessionFixture()
			const runtime = new BrowserRuntime(
				session,
				{ privacy: 'p1', terms: 't1' },
				vi.fn<typeof fetch>(async () =>
					Response.json({
						authorizationUrl,
						expiresAt: fixture.generatedAt,
					}),
				),
			)
			await expect(
				runtime.start(new AbortController().signal),
			).rejects.toMatchObject({ code: 'TEMPORARY_UNAVAILABLE' })
		},
	)
	it('pagehide clears data and prevents delayed pageshow or auth events from restoring it', async () => {
		const windowTarget = new EventTarget()
		const documentTarget = Object.assign(new EventTarget(), {
			visibilityState: 'visible',
		})
		vi.stubGlobal('window', windowTarget)
		vi.stubGlobal('document', documentTarget)
		const { session, setUID } = sessionFixture()
		const runtime = new BrowserRuntime(
			session,
			{ privacy: 'p1', terms: 't1' },
			vi.fn<typeof fetch>(async (path) =>
				path === '/api/auth/session/complete'
					? new Response(null, { status: 204 })
					: Response.json(fixture),
			),
		)
		const dispose = runtime.mount()
		setUID('synthetic')
		await settle()
		await vi.waitFor(() =>
			expect(runtime.memory.getSnapshot().data).not.toBeNull(),
		)
		windowTarget.dispatchEvent(new Event('pagehide'))
		expect(runtime.memory.getSnapshot().data).toBeNull()
		setUID('another')
		await settle()
		expect(runtime.memory.getSnapshot().phase).toBe('bootstrapping')
		let resolve: (value: string | null) => void = () => {}
		session.recheck = () =>
			new Promise((yes) => {
				resolve = yes
			})
		windowTarget.dispatchEvent(new Event('pageshow'))
		windowTarget.dispatchEvent(new Event('pagehide'))
		resolve('another')
		await settle()
		expect(runtime.memory.getSnapshot().data).toBeNull()
		dispose()
	})
})
