// @vitest-environment jsdom
import { createMemoryHistory, RouterProvider } from '@tanstack/react-router'
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import fixture from '../../docs/mypage/fixtures/available.json'
import monthFixture from '../../docs/mypage/fixtures/month/current.json'
import { createApp } from './app'
import { RequestError } from './features/mypage/memory'
import {
	type AnalyticsPort,
	ConsentStore,
	consentKey,
	createPrivacy,
	type PreferenceStorage,
} from './privacy'
import { POLICY_VERSIONS } from './public-policy-config'
import { BrowserRuntime, type BrowserSession } from './runtime'

;(globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true

// jsdom は dialog 要素の開閉メソッドを実装していない。アプリの実装に依存しない
// 最小限の状態（open属性とcloseイベント）だけをエミュレートする。
if (typeof HTMLDialogElement.prototype.showModal !== 'function') {
	HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
		this.open = true
	}
	HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
		if (!this.open) return
		this.open = false
		this.dispatchEvent(new Event('close'))
	}
}

// jsdom は scrollTo を未実装ログとして出力するだけのため、
// ルーターのスクロール指示を静かな no-op に置き換える。
window.scrollTo = () => {}
Element.prototype.scrollIntoView = () => {}

let activeRoot: Root | null = null
let activeContainer: HTMLElement | null = null
let activeRuntime: BrowserRuntime | null = null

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

function consentFixture() {
	const values = new Map<string, string>()
	const storage: PreferenceStorage = {
		getItem: (key) => values.get(key) ?? null,
		setItem: (key, value) => {
			values.set(key, value)
		},
		removeItem: (key) => {
			values.delete(key)
		},
	}
	const port: AnalyticsPort = { start: vi.fn(), stop: vi.fn(), send: vi.fn() }
	return {
		port,
		values,
		services: createPrivacy(new ConsentStore(storage), port),
	}
}

function makeRuntime(session: BrowserSession, request: typeof fetch) {
	activeRuntime = new BrowserRuntime(
		session,
		{ privacy: 'p1', terms: 't1' },
		request,
	)
	return activeRuntime
}

async function renderApp(options: {
	entry: string
	runtime: BrowserRuntime
	services: ReturnType<typeof createPrivacy>
}) {
	const router = createApp(
		options.runtime,
		createMemoryHistory({ initialEntries: [options.entry] }),
		options.services,
	)
	activeContainer = document.createElement('div')
	document.body.appendChild(activeContainer)
	activeRoot = createRoot(activeContainer)
	await act(async () => {
		activeRoot?.render(<RouterProvider router={router} />)
	})
	return router
}

async function flush(rounds = 12) {
	for (let i = 0; i < rounds; i++)
		await act(async () => {
			await Promise.resolve()
		})
}

function button(text: string, ariaLabel?: string) {
	return (
		[...document.querySelectorAll<HTMLButtonElement>('button')].find((item) =>
			ariaLabel
				? item.getAttribute('aria-label') === ariaLabel
				: item.textContent?.includes(text),
		) ?? null
	)
}

function link(text: string) {
	return (
		[...document.querySelectorAll<HTMLAnchorElement>('a')].find(
			(item) => item.textContent?.trim() === text,
		) ?? null
	)
}

function status(enabled: boolean) {
	return Response.json({ maintenanceEnabled: enabled })
}

function unmountApp() {
	const root = activeRoot
	const container = activeContainer
	const runtime = activeRuntime
	if (root)
		act(() => {
			root.unmount()
		})
	container?.remove()
	runtime?.memory.dispose()
	activeRoot = null
	activeContainer = null
	activeRuntime = null
}

afterEach(unmountApp)

describe('app interactive flows', () => {
	it('keeps the given consent while a policy is read', async () => {
		const router = await renderApp({
			entry: '/login',
			runtime: makeRuntime(sessionFixture().session, async () => status(false)),
			services: consentFixture().services,
		})
		await flush()
		const box = () =>
			document.querySelector<HTMLInputElement>('main input[type="checkbox"]')
		await act(async () => box()?.click())
		await act(async () =>
			document.querySelector<HTMLElement>('label a[href="/terms"]')?.click(),
		)
		await flush()
		expect(box()).toBeNull()
		await act(async () => router.history.back())
		await flush()
		expect(box()?.checked).toBe(true)
	})

	it('does not restore a consent withdrawn after opening a policy in another tab', async () => {
		const router = await renderApp({
			entry: '/login',
			runtime: makeRuntime(sessionFixture().session, async () => status(false)),
			services: consentFixture().services,
		})
		await flush()
		const box = () =>
			document.querySelector<HTMLInputElement>('main input[type="checkbox"]')
		await act(async () => box()?.click())
		await act(async () => {
			document
				.querySelector<HTMLElement>('label a[href="/terms"]')
				?.dispatchEvent(
					new MouseEvent('click', {
						bubbles: true,
						cancelable: true,
						ctrlKey: true,
					}),
				)
		})
		expect(router.state.location.pathname).toBe('/login')
		if (box()?.checked) await act(async () => box()?.click())
		expect(box()?.checked).toBe(false)
		await act(async () => router.navigate({ to: '/contact' }))
		await flush()
		await act(async () => router.history.back())
		await flush()
		expect(box()?.checked).toBe(false)
	})

	it('does not carry the consent over to a login page opened anew', async () => {
		const router = await renderApp({
			entry: '/login',
			runtime: makeRuntime(sessionFixture().session, async () => status(false)),
			services: consentFixture().services,
		})
		await flush()
		const boxes = () => [
			...document.querySelectorAll<HTMLInputElement>(
				'main input[type="checkbox"]',
			),
		]
		for (const index of [0, 1]) await act(async () => boxes()[index]?.click())
		expect(boxes().map((item) => item.checked)).toEqual([true, true])
		await act(async () =>
			document.querySelector<HTMLElement>('label a[href="/terms"]')?.click(),
		)
		await flush()
		await act(async () => router.navigate({ to: '/login' }))
		await flush()
		expect(boxes().map((item) => item.checked)).toEqual([false, false])
		await act(async () => router.history.go(-2))
		await flush()
		expect(boxes().map((item) => item.checked)).toEqual([false, false])
	})

	it('requires both policy consents before login, keeps analytics silent and retries after a failure', async () => {
		const { session } = sessionFixture()
		const { port, services } = consentFixture()
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/public/mypage-status') return status(false)
			if (path === '/api/auth/youtube/start')
				return Response.json(
					{ error: { code: 'TEMPORARY_UNAVAILABLE' } },
					{ status: 503 },
				)
			throw new Error(`unexpected request: ${String(path)}`)
		})
		const runtime = makeRuntime(session, request)
		await renderApp({ entry: '/login', runtime, services })
		await flush()
		expect(document.body.textContent).toContain('マイページへログイン')
		const start = button('YouTubeでログイン')
		expect(start).toBeTruthy()
		expect(start?.disabled).toBe(true)
		const consents = [
			...document.querySelectorAll<HTMLInputElement>(
				'main input[type="checkbox"]',
			),
		]
		expect(consents).toHaveLength(2)
		await act(async () => {
			consents[0]?.click()
		})
		expect(start?.disabled).toBe(true)
		await act(async () => {
			consents[1]?.click()
		})
		expect(start?.disabled).toBe(false)
		await act(async () => {
			start?.click()
		})
		await flush()
		expect(request.mock.calls.map(([path]) => path)).toEqual([
			'/api/public/mypage-status',
			'/api/auth/youtube/start',
		])
		expect(JSON.parse(String(request.mock.calls[1]?.[1]?.body))).toEqual({
			privacyPolicyVersion: 'p1',
			privacyAccepted: true,
			termsVersion: 't1',
			termsAccepted: true,
		})
		expect(document.body.textContent).toContain(
			'手続きを完了できませんでした。少し待ってから、もう一度お試しください。',
		)
		expect(button('YouTubeでログイン')?.disabled).toBe(false)
		await act(async () => {
			button('YouTubeでログイン')?.click()
		})
		await flush()
		expect(
			request.mock.calls.filter(([path]) => path === '/api/auth/youtube/start'),
		).toHaveLength(2)
		expect(document.body.textContent).toContain(
			'手続きを完了できませんでした。少し待ってから、もう一度お試しください。',
		)
		expect(port.start).not.toHaveBeenCalled()
		expect(port.send).not.toHaveBeenCalled()
	})

	it('interrupts a pending login on pagehide without an error or navigation', async () => {
		const { session } = sessionFixture()
		const { port, services } = consentFixture()
		let releaseStart: (response: Response) => void = () => {}
		let startSignal: AbortSignal | null | undefined
		const request = vi.fn<typeof fetch>(async (path, init) => {
			if (path === '/api/public/mypage-status') return status(false)
			if (path === '/api/auth/youtube/start') {
				startSignal = init?.signal
				return new Promise<Response>((resolve) => {
					releaseStart = resolve
				})
			}
			throw new Error(`unexpected request: ${String(path)}`)
		})
		const runtime = makeRuntime(session, request)
		await renderApp({ entry: '/login', runtime, services })
		await flush()
		const consents = [
			...document.querySelectorAll<HTMLInputElement>(
				'main input[type="checkbox"]',
			),
		]
		await act(async () => {
			consents[0]?.click()
			consents[1]?.click()
		})
		await act(async () => {
			button('YouTubeでログイン')?.click()
		})
		expect(document.body.textContent).toContain('手続きを開始しています…')
		expect(startSignal).toBeTruthy()
		expect(startSignal?.aborted).toBe(false)
		await act(async () => {
			window.dispatchEvent(new Event('pagehide'))
		})
		expect(startSignal?.aborted).toBe(true)
		expect(document.body.textContent).not.toContain('手続きを開始しています…')
		expect(document.body.textContent).not.toContain(
			'手続きを完了できませんでした',
		)
		releaseStart(
			Response.json({
				authorizationUrl: 'https://accounts.google.com/o/oauth2/v2/auth',
			}),
		)
		await flush()
		expect(document.body.textContent).not.toContain(
			'手続きを完了できませんでした',
		)
		expect(port.send).not.toHaveBeenCalled()
	})

	it('keeps the login button busy until the Google page opens so that a second start cannot invalidate the first', async () => {
		const { session } = sessionFixture()
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/public/mypage-status') return status(false)
			if (path === '/api/auth/youtube/start')
				return Response.json({
					authorizationUrl: 'https://accounts.google.com/o/oauth2/v2/auth',
				})
			throw new Error(`unexpected request: ${String(path)}`)
		})
		const starts = () =>
			request.mock.calls.filter(([path]) => path === '/api/auth/youtube/start')
				.length
		await renderApp({
			entry: '/login',
			runtime: makeRuntime(session, request),
			services: consentFixture().services,
		})
		await flush()
		await act(async () => {
			for (const consent of document.querySelectorAll<HTMLInputElement>(
				'main input[type="checkbox"]',
			))
				consent.click()
		})
		vi.useFakeTimers()
		const assign = vi.fn()
		vi.stubGlobal('location', { assign })
		try {
			const press = async () => {
				await act(async () => {
					document
						.querySelector<HTMLButtonElement>('main button.primary')
						?.click()
				})
				await flush()
			}
			// 移動先を記録するだけで移動しないため、移動の応答を待っている間と同じ状態が続く。
			await press()
			expect(assign).toHaveBeenCalledExactlyOnceWith(
				'https://accounts.google.com/o/oauth2/v2/auth',
			)
			expect(button('手続きを開始しています…')?.disabled).toBe(true)
			await press()
			expect(starts()).toBe(1)
			// 「戻る」で復元された画面では、すぐにやり直せる。
			await act(async () => {
				window.dispatchEvent(new Event('pagehide'))
				window.dispatchEvent(new Event('pageshow'))
			})
			await flush()
			expect(button('YouTubeでログイン')?.disabled).toBe(false)
			await press()
			expect(starts()).toBe(2)
			expect(button('手続きを開始しています…')?.disabled).toBe(true)
			// 移動が取り消されてこの画面に残った人も、再読み込みせずにやり直せる。
			await act(async () => {
				await vi.advanceTimersByTimeAsync(10_000)
			})
			expect(button('YouTubeでログイン')?.disabled).toBe(false)
		} finally {
			vi.unstubAllGlobals()
			vi.useRealTimers()
		}
	})

	it('confirms the channel, signs in once and follows an internal link without a full reload', async () => {
		const { session } = sessionFixture()
		const { port, services } = consentFixture()
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/public/mypage-status') return status(false)
			if (path === '/api/auth/youtube/channel')
				return Response.json({
					purpose: 'login',
					displayName: 'Synthetic channel',
					handle: '@synthetic',
					avatarUrl: null,
					confirmationRef: 'a'.repeat(64),
				})
			if (path === '/api/auth/youtube/confirm')
				return Response.json({
					purpose: 'login',
					customToken: 'synthetic-custom',
				})
			if (path === '/api/auth/session/complete')
				return new Response(null, { status: 204 })
			if (path === '/api/mypage') return Response.json(fixture)
			throw new Error(`unexpected request: ${String(path)}`)
		})
		const runtime = makeRuntime(session, request)
		const router = await renderApp({
			entry: '/login/channel-confirm',
			runtime,
			services,
		})
		await flush()
		expect(document.body.textContent).toContain('Synthetic channel')
		await act(async () => {
			button('このチャンネルでログイン')?.click()
		})
		await flush(20)
		expect(session.signIn).toHaveBeenCalledExactlyOnceWith('synthetic-custom')
		expect(document.body.textContent).toContain('おかえりなさい。')
		expect(document.body.textContent).toContain('読書')
		expect(port.send).not.toHaveBeenCalled()
		const privacy = link('プライバシー')
		expect(privacy).toBeTruthy()
		await act(async () => {
			privacy?.click()
		})
		await flush()
		expect(router.state.location.pathname).toBe('/privacy')
		expect(document.body.textContent).toContain('プライバシーポリシー')
		expect(document.body.textContent).not.toContain('おかえりなさい')
	})

	it('shows the loading state, never a failure, when the my page opens right after login', async () => {
		const { session } = sessionFixture()
		const { services } = consentFixture()
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/public/mypage-status') return status(false)
			if (path === '/api/auth/youtube/channel')
				return Response.json({
					purpose: 'login',
					displayName: 'Synthetic channel',
					handle: '@synthetic',
					avatarUrl: null,
					confirmationRef: 'a'.repeat(64),
				})
			if (path === '/api/auth/youtube/confirm')
				return Response.json({
					purpose: 'login',
					customToken: 'synthetic-custom',
				})
			if (path === '/api/auth/session/complete')
				return new Response(null, { status: 204 })
			if (path === '/api/mypage') return Response.json(fixture)
			if (path === '/api/mypage/month') return Response.json(monthFixture)
			throw new Error(`unexpected request: ${String(path)}`)
		})
		const runtime = makeRuntime(session, request)
		await renderApp({ entry: '/login/channel-confirm', runtime, services })
		await flush()
		// すぐに書き換わる文も、書き換え前の文字と追加された要素から拾う。
		const shown: string[] = []
		const record = (changes: MutationRecord[]) => {
			for (const change of changes) {
				shown.push(change.oldValue ?? '')
				for (const node of change.addedNodes) shown.push(node.textContent ?? '')
				for (const node of change.removedNodes)
					shown.push(node.textContent ?? '')
			}
		}
		const observer = new MutationObserver(record)
		observer.observe(document.body, {
			childList: true,
			characterData: true,
			characterDataOldValue: true,
			subtree: true,
		})
		await act(async () => {
			button('このチャンネルでログイン')?.click()
		})
		await flush(20)
		record(observer.takeRecords())
		observer.disconnect()
		expect(document.body.textContent).toContain('読書')
		expect(shown.join()).toContain('読み込んでいます…')
		expect(shown.join()).not.toContain('取得できませんでした')
		expect(shown.join()).not.toContain('取得できません')
	})

	it.each([
		{ label: 'プライバシー', path: '/privacy', viaAccountPanel: false },
		{ label: '利用規約', path: '/terms', viaAccountPanel: false },
		{ label: 'お問い合わせ', path: '/contact', viaAccountPanel: false },
		{ label: 'アカウント管理', path: '/mypage/account', viaAccountPanel: true },
	])(
		'moves to $path from the my page through the router and shows the data again on return',
		async ({ label, path, viaAccountPanel }) => {
			const { session } = sessionFixture()
			const { services } = consentFixture()
			const request = vi.fn<typeof fetch>(async (requestPath) => {
				if (requestPath === '/api/public/mypage-status') return status(false)
				if (requestPath === '/api/auth/youtube/channel')
					return Response.json({
						purpose: 'login',
						displayName: 'Synthetic channel',
						handle: '@synthetic',
						avatarUrl: null,
						confirmationRef: 'a'.repeat(64),
					})
				if (requestPath === '/api/auth/youtube/confirm')
					return Response.json({
						purpose: 'login',
						customToken: 'synthetic-custom',
					})
				if (requestPath === '/api/auth/session/complete')
					return new Response(null, { status: 204 })
				if (requestPath === '/api/mypage') return Response.json(fixture)
				throw new Error(`unexpected request: ${String(requestPath)}`)
			})
			const runtime = makeRuntime(session, request)
			const router = await renderApp({
				entry: '/login/channel-confirm',
				runtime,
				services,
			})
			await flush()
			await act(async () => {
				button('このチャンネルでログイン')?.click()
			})
			await flush(20)
			const dataRequests = () =>
				request.mock.calls.filter(([p]) => p === '/api/mypage').length
			expect(document.body.textContent).toContain('読書')
			expect(dataRequests()).toBe(1)
			if (viaAccountPanel)
				await act(async () => {
					button('', 'アカウントを開く')?.click()
				})
			const target = link(label)
			expect(target).toBeTruthy()
			// 素の <a> へのクリックはルーターを経由せず、jsdom では遷移しない。
			// Link ならルーターが遷移先を更新し、アプリ全体の再読み込みも起きない。
			await act(async () => {
				target?.click()
			})
			await flush()
			expect(router.state.location.pathname).toBe(path)
			expect(document.body.textContent).not.toContain('おかえりなさい')
			await act(async () => {
				router.history.back()
			})
			await flush(20)
			expect(router.state.location.pathname).toBe('/mypage')
			expect(document.body.textContent).toContain('おかえりなさい。')
			expect(document.body.textContent).toContain('読書')
			// 保護ルートの内側（アカウント管理）の往復では、取得済みの値を再取得せず表示する。
			// 公開ページから戻るときは、メンテナンス状態の再確認で個人データを一度閉じる。
			if (viaAccountPanel) expect(dataRequests()).toBe(1)
		},
	)

	it.each([
		{ label: 'signed-in', uid: 'synthetic', shown: '/mypage' },
		{ label: 'signed-out', uid: null, shown: '/login' },
	])(
		'returns to the page a $label visitor came from with a single back',
		async ({ uid, shown }) => {
			const { session, setUID } = sessionFixture()
			setUID(uid)
			const request = vi.fn<typeof fetch>(async (path) => {
				if (path === '/api/public/mypage-status') return status(false)
				if (path === '/api/auth/session/complete')
					return new Response(null, { status: 204 })
				if (path === '/api/mypage') return Response.json(fixture)
				throw new Error(`unexpected request: ${String(path)}`)
			})
			const router = await renderApp({
				entry: '/contact',
				runtime: makeRuntime(session, request),
				services: consentFixture().services,
			})
			// ログイン済みなら /login から /mypage へ、未ログインなら逆へ、アプリが自動で移す。
			for (const to of ['/login', '/mypage', '/mypage/account']) {
				await act(async () => {
					await router.navigate({ to })
				})
				await flush(20)
				expect(router.state.location.pathname).toBe(
					uid && to === '/mypage/account' ? to : shown,
				)
				await act(async () => {
					router.history.back()
				})
				await flush(20)
				expect(router.state.location.pathname).toBe('/contact')
			}
		},
	)

	it('leaves neither the finished confirmation nor its expired notice behind the back button', async () => {
		const { session } = sessionFixture()
		let consumed = false
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/public/mypage-status') return status(false)
			if (path === '/api/auth/youtube/channel')
				return consumed
					? Response.json(
							{ error: { code: 'OAUTH_TRANSACTION_REQUIRED' } },
							{ status: 400 },
						)
					: Response.json({
							purpose: 'login',
							displayName: 'Synthetic channel',
							handle: '@synthetic',
							avatarUrl: null,
							confirmationRef: 'a'.repeat(64),
						})
			if (path === '/api/auth/youtube/confirm') {
				consumed = true
				return Response.json({
					purpose: 'login',
					customToken: 'synthetic-custom',
				})
			}
			if (path === '/api/auth/session/complete')
				return new Response(null, { status: 204 })
			if (path === '/api/mypage') return Response.json(fixture)
			throw new Error(`unexpected request: ${String(path)}`)
		})
		const router = await renderApp({
			entry: '/contact',
			runtime: makeRuntime(session, request),
			services: consentFixture().services,
		})
		const openConfirmation = async () => {
			await act(async () => {
				await router.navigate({ to: '/login/channel-confirm' })
			})
			await flush(20)
		}
		const back = async () => {
			await act(async () => {
				router.history.back()
			})
			await flush(20)
		}
		await openConfirmation()
		await act(async () => {
			button('このチャンネルでログイン')?.click()
		})
		await flush(20)
		expect(router.state.location.pathname).toBe('/mypage')
		await back()
		expect(router.state.location.pathname).toBe('/contact')
		// 使い終わった確認の画面を開き直した人には、理由を示したまま前の画面へ戻れるようにする。
		await openConfirmation()
		expect(router.state.location.pathname).toBe('/login')
		expect(document.body.textContent).toContain(
			'手続きの有効期限が切れたか、別の画面でやり直されています。',
		)
		await back()
		expect(router.state.location.pathname).toBe('/contact')
	})

	it('completes support verification as a memory-only reference and forgets it on route change', async () => {
		const { session } = sessionFixture()
		const { port, services } = consentFixture()
		const requestRef = 'b'.repeat(64)
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/public/mypage-status') return status(false)
			if (path === '/api/auth/youtube/channel')
				return Response.json({
					purpose: 'support',
					supportPurpose: 'delete',
					displayName: 'Synthetic channel',
					handle: '@synthetic',
					avatarUrl: null,
					confirmationRef: 'a'.repeat(64),
				})
			if (path === '/api/auth/youtube/confirm')
				return Response.json({ purpose: 'support', requestRef })
			throw new Error(`unexpected request: ${String(path)}`)
		})
		const runtime = makeRuntime(session, request)
		const router = await renderApp({
			entry: '/login/channel-confirm',
			runtime,
			services,
		})
		await flush()
		expect(document.body.textContent).toContain('保存データの削除依頼')
		await act(async () => {
			button('この依頼の本人確認を完了する')?.click()
		})
		await flush(20)
		expect(router.state.location.pathname).toBe('/contact')
		expect(document.body.textContent).toContain('依頼の本人確認が完了しました')
		expect(document.body.textContent).toContain(requestRef)
		expect(request.mock.calls.map(([path]) => path)).not.toContain(
			'/api/auth/session/complete',
		)
		expect(session.signIn).not.toHaveBeenCalled()
		expect(port.send).not.toHaveBeenCalled()
		await act(async () => {
			link('トップへ戻る')?.click()
		})
		await flush()
		expect(document.body.textContent).not.toContain(requestRef)
		await act(async () => {
			link('お問い合わせ')?.click()
		})
		await flush()
		expect(router.state.location.pathname).toBe('/contact')
		expect(document.body.textContent).not.toContain(
			'依頼の本人確認が完了しました',
		)
		expect(document.body.textContent).not.toContain(requestRef)
	})

	const supportChannel = {
		purpose: 'support',
		supportPurpose: 'delete',
		displayName: 'Synthetic channel',
		handle: '@synthetic',
		avatarUrl: null,
		confirmationRef: 'a'.repeat(64),
	}
	const supportRestart = '届いた本人確認リンクをもう一度開いてください。'
	const failure = (code: string, httpStatus: number) =>
		Response.json({ error: { code } }, { status: httpStatus })
	const mainText = () => document.querySelector('main')?.textContent ?? ''
	const supportGuidance =
		'ご自身で依頼し、運営からの返信でこのリンクを受け取った場合だけ進んでください。心当たりがなければ、この画面を閉じてください。'

	it.each([
		['delete', '保存データの削除依頼'],
		['revoke', 'すべてのログインの解除依頼'],
		['disclosure', '保存データの開示依頼'],
	])(
		'shows the request, guidance and reply destination before confirming %s',
		async (supportPurpose, label) => {
			const { session } = sessionFixture()
			const { services } = consentFixture()
			const request = vi.fn<typeof fetch>(async (path) => {
				if (path === '/api/public/mypage-status') return status(false)
				if (path === '/api/auth/youtube/channel')
					return Response.json({ ...supportChannel, supportPurpose })
				throw new Error(`unexpected request: ${String(path)}`)
			})
			await renderApp({
				entry: '/login/channel-confirm',
				runtime: makeRuntime(session, request),
				services,
			})
			await flush()
			expect(button('この依頼の本人確認を完了する')).toBeTruthy()
			expect(mainText()).toContain(label)
			expect(mainText()).toContain(supportGuidance)
			expect(mainText()).toContain(
				'次の画面に表示される参照番号を、本人確認のリンクが届いたメールに返信していただいたあと、対応を進めます。',
			)
			expect(
				mainText().includes(
					'開示内容は、依頼を受け付けた連絡先にお送りします。',
				),
			).toBe(supportPurpose === 'disclosure')
		},
	)

	it('starts the support verification without the saved login even after a failed logout', async () => {
		const { session, setUID } = sessionFixture()
		setUID('synthetic')
		session.signOut = vi.fn(async () => {
			throw new Error('synthetic failure')
		})
		const { services } = consentFixture()
		const challenge = 'c'.repeat(64)
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/public/mypage-status') return status(false)
			if (path === '/api/auth/session/complete')
				return new Response(null, { status: 204 })
			if (String(path).startsWith('/api/mypage')) return Response.json(fixture)
			if (path === '/api/auth/youtube/start')
				return failure('TEMPORARY_UNAVAILABLE', 503)
			throw new Error(`unexpected request: ${String(path)}`)
		})
		const runtime = makeRuntime(session, request)
		const router = await renderApp({ entry: '/mypage', runtime, services })
		await flush(20)
		await act(async () => {
			await runtime.memory.logout()
		})
		await flush()
		// 通常のログインでは、ログアウトの再試行だけを案内する。
		expect(router.state.location.pathname).toBe('/login')
		expect(button('ログアウトを再試行')).toBeTruthy()
		expect(button('YouTubeでログイン')).toBeNull()

		await act(async () => {
			await router.navigate({
				to: '/login',
				search: { supportChallenge: challenge },
			})
		})
		await flush()
		expect(button('ログアウトを再試行')).toBeNull()
		// 依頼の本人確認では、チェックボックスの代わりに、両文書へのリンクを添えたボタン1つで同意する。
		expect(document.querySelector('main input[type="checkbox"]')).toBeNull()
		const start = button('同意して本人確認を始める')
		expect(start?.disabled).toBe(false)
		const consent = start?.previousElementSibling
		expect(consent?.textContent).toBe(
			'プライバシーポリシーと利用規約をご確認ください。「同意して本人確認を始める」を押すと、両方に同意してGoogleの認証画面へ進みます。',
		)
		expect(
			[...(consent?.querySelectorAll('a') ?? [])].map((link) =>
				link.getAttribute('href'),
			),
		).toEqual(['/privacy', '/terms'])
		// 同意しない人には、YouTubeを使わずに連絡できる窓口を示す。
		const alternative = start?.nextElementSibling
		expect(alternative?.textContent).toBe(
			'同意しない場合や、Google連携を解除済みなどでこの方法を利用できない場合は、お問い合わせからご連絡ください。個別の確認方法をご案内します。',
		)
		expect(alternative?.querySelector('a')?.getAttribute('href')).toBe(
			'/contact',
		)
		expect(mainText()).toContain(supportGuidance)
		expect(mainText()).toContain(
			'確認後に表示される参照番号を、本人確認のリンクが届いたメールに返信していただくと、ご依頼に対応します。',
		)
		// 押す前には、何も送らない。
		expect(
			request.mock.calls.filter(([path]) => path === '/api/auth/youtube/start'),
		).toHaveLength(0)
		await act(async () => {
			start?.click()
		})
		await flush()
		const started = request.mock.calls.filter(
			([path]) => path === '/api/auth/youtube/start',
		)
		expect(started).toHaveLength(1)
		// ボタンを押した時点で、通常のログインと同じ同意の項目と現在の版を送る。
		expect(JSON.parse(String(started[0]?.[1]?.body))).toEqual({
			supportChallenge: challenge,
			privacyPolicyVersion: 'p1',
			privacyAccepted: true,
			termsVersion: 't1',
			termsAccepted: true,
		})
		expect(started[0]?.[1]?.headers).not.toHaveProperty('Authorization')
	})

	it('keeps the support verification disabled and sends nothing when the request link is invalid', async () => {
		const { session } = sessionFixture()
		const { services } = consentFixture()
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/public/mypage-status') return status(false)
			if (path === '/api/auth/session/complete')
				return new Response(null, { status: 204 })
			if (String(path).startsWith('/api/mypage')) return Response.json(fixture)
			throw new Error(`unexpected request: ${String(path)}`)
		})
		const runtime = makeRuntime(session, request)
		await renderApp({
			entry: '/login?supportInvalid=true',
			runtime,
			services,
		})
		await flush(20)
		expect(mainText()).toContain('本人確認リンクが無効です。')
		// 依頼の入口は同意済みとして扱われるため、開始を止めるのは無効リンクの判定だけである。
		const start = button('同意して本人確認を始める')
		expect(start?.disabled).toBe(true)
		await act(async () => {
			start?.click()
		})
		await flush()
		expect(
			request.mock.calls.filter(([path]) => path === '/api/auth/youtube/start'),
		).toHaveLength(0)
	})

	it('retries a temporary channel failure in place and still requires the explicit support confirmation', async () => {
		const { session } = sessionFixture()
		const { services } = consentFixture()
		let available = false
		let checking: Promise<void> | null = null
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/public/mypage-status') return status(false)
			if (path === '/api/auth/youtube/channel') {
				await checking
				return available
					? Response.json(supportChannel)
					: failure('TEMPORARY_UNAVAILABLE', 503)
			}
			throw new Error(`unexpected request: ${String(path)}`)
		})
		const runtime = makeRuntime(session, request)
		const router = await renderApp({
			entry: '/login/channel-confirm',
			runtime,
			services,
		})
		await flush()
		const channelRequests = () =>
			request.mock.calls.filter(
				([path]) => path === '/api/auth/youtube/channel',
			).length
		expect(channelRequests()).toBe(1)
		const announced = document.querySelector('main [role="alert"]')
		const progress = document.querySelector('main [role="status"]')
		expect(announced?.textContent).toContain('もう一度お試しください')
		expect(progress?.textContent).toBe('')
		// 用途はまだ分からないので、ログインと依頼の両方の道を残す。
		expect(document.querySelector('main a[href="/contact"]')).toBeTruthy()
		expect(link('ログインからやり直す')).toBeTruthy()
		// 自動の読み込みが失敗しただけでは、フォーカスを動かさない。
		expect(document.activeElement).toBe(document.body)
		let release = () => {}
		checking = new Promise((resolve) => {
			release = resolve
		})
		const retry = button('再試行')
		retry?.focus()
		await act(async () => {
			retry?.click()
		})
		expect(retry?.getAttribute('aria-disabled')).toBe('true')
		// ブラウザは、disabledになったボタンからフォーカスを外す。
		expect(retry?.disabled).toBe(false)
		await act(async () => {
			retry?.click()
		})
		release()
		await flush()
		expect(channelRequests()).toBe(2)
		expect(button('再試行')).toBe(retry)
		expect(document.activeElement).toBe(retry)
		// 再失敗も読み上げられるよう、同じ通知用の要素に文を入れ直す。
		expect(document.querySelector('main [role="alert"]')).toBe(announced)
		expect(document.querySelector('main [role="status"]')).toBe(progress)
		expect(announced?.textContent).toContain('もう一度お試しください')
		available = true
		const heading = document.querySelector<HTMLElement>('main h1')
		const focus = vi.spyOn(heading as HTMLElement, 'focus')
		await act(async () => {
			button('再試行')?.click()
		})
		await flush()
		expect(channelRequests()).toBe(3)
		expect(router.state.location.pathname).toBe('/login/channel-confirm')
		expect(mainText()).toContain('保存データの削除依頼')
		expect(button('この依頼の本人確認を完了する')).toBeTruthy()
		expect(button('再試行')).toBeNull()
		// 完了ボタンへフォーカスが移ると、続けて押したキーで完了してしまう。
		expect(retry?.isConnected).toBe(false)
		expect(focus).toHaveBeenCalledOnce()
		expect(focus).toHaveBeenCalledWith({ preventScroll: true })
		expect(document.activeElement).toBe(document.querySelector('main h1'))
		expect(link('ログインからやり直す')).toBeNull()
		expect(request.mock.calls.map(([path]) => path)).not.toContain(
			'/api/auth/youtube/confirm',
		)
	})

	it('does not move focus when the channel loads on its own or the user has already moved on', async () => {
		const { session } = sessionFixture()
		const { services } = consentFixture()
		let available = true
		let checking: Promise<void> | null = null
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/public/mypage-status') return status(false)
			await checking
			return available
				? Response.json(supportChannel)
				: failure('TEMPORARY_UNAVAILABLE', 503)
		})
		const open = async () => {
			await renderApp({
				entry: '/login/channel-confirm',
				runtime: makeRuntime(session, request),
				services,
			})
			await flush()
		}
		await open()
		expect(button('この依頼の本人確認を完了する')).toBeTruthy()
		expect(document.activeElement).toBe(document.body)
		act(() => activeRoot?.unmount())
		activeContainer?.remove()

		available = false
		await open()
		let release = () => {}
		checking = new Promise((resolve) => {
			release = resolve
		})
		available = true
		await act(async () => {
			button('再試行')?.click()
		})
		const elsewhere = document.querySelector<HTMLElement>('footer a')
		elsewhere?.focus()
		release()
		await flush()
		expect(button('この依頼の本人確認を完了する')).toBeTruthy()
		expect(elsewhere).toBeTruthy()
		expect(document.activeElement).toBe(elsewhere)
	})

	it('does not offer an in-place retry after the confirmation page was interrupted', async () => {
		const { session } = sessionFixture()
		const { services } = consentFixture()
		const request = vi.fn<typeof fetch>(async (path) =>
			path === '/api/public/mypage-status'
				? status(false)
				: failure('TEMPORARY_UNAVAILABLE', 503),
		)
		const runtime = makeRuntime(session, request)
		await renderApp({ entry: '/login/channel-confirm', runtime, services })
		await flush()
		expect(button('再試行')).toBeTruthy()
		await act(async () => {
			window.dispatchEvent(new Event('pagehide'))
		})
		expect(button('再試行')).toBeNull()
		expect(mainText()).toContain('確認が中断されました')
		expect(document.querySelector('main a[href="/contact"]')).toBeTruthy()
	})

	it.each([
		{ code: 'OAUTH_TRANSACTION_EXPIRED', httpStatus: 410 },
		{ code: 'OAUTH_TRANSACTION_CHANGED', httpStatus: 409 },
		{ code: 'PRIVACY_RECONSENT_REQUIRED', httpStatus: 403 },
		{ code: 'POLICY_VERSION_OUTDATED', httpStatus: 409 },
		{ code: 'RATE_LIMITED', httpStatus: 429 },
		{ code: 'TEMPORARY_UNAVAILABLE', httpStatus: 503 },
	])(
		'sends a support confirmation that failed with $code back to the request link, not to the login',
		async ({ code, httpStatus }) => {
			const { session } = sessionFixture()
			const { services } = consentFixture()
			const request = vi.fn<typeof fetch>(async (path) => {
				if (path === '/api/public/mypage-status') return status(false)
				if (path === '/api/auth/youtube/channel')
					return Response.json(supportChannel)
				if (path === '/api/auth/youtube/confirm')
					return failure(code, httpStatus)
				throw new Error(`unexpected request: ${String(path)}`)
			})
			const runtime = makeRuntime(session, request)
			await renderApp({ entry: '/login/channel-confirm', runtime, services })
			await flush()
			await act(async () => {
				button('この依頼の本人確認を完了する')?.click()
			})
			await flush()
			expect(mainText()).toContain(supportRestart)
			expect(mainText()).not.toContain('ログイン')
			expect(document.querySelector('main a[href="/contact"]')).toBeTruthy()
			// 結果が分からない確認を、画面から自動でも手動でも送り直さない。
			expect(button('再試行')).toBeNull()
			expect(
				request.mock.calls.filter(
					([path]) => path === '/api/auth/youtube/confirm',
				),
			).toHaveLength(1)
		},
	)

	it('keeps the request link guidance when an expired transaction returns to the login page', async () => {
		const { session } = sessionFixture()
		const { services } = consentFixture()
		const request = vi.fn<typeof fetch>(async (path) =>
			path === '/api/public/mypage-status'
				? status(false)
				: failure('OAUTH_TRANSACTION_EXPIRED', 410),
		)
		const runtime = makeRuntime(session, request)
		const router = await renderApp({
			entry: '/login/channel-confirm',
			runtime,
			services,
		})
		await flush()
		expect(router.state.location.pathname).toBe('/login')
		expect(mainText()).toContain(supportRestart)
		expect(document.querySelector('main a[href="/contact"]')).toBeTruthy()
	})

	it('does not mention requests on the login page after an ordinary login failure', async () => {
		const { session } = sessionFixture()
		const { services } = consentFixture()
		const runtime = makeRuntime(session, async () => status(false))
		await renderApp({ entry: '/login?error=oauth_denied', runtime, services })
		await flush()
		expect(button('YouTubeでログイン')).toBeTruthy()
		expect(mainText()).not.toContain(supportRestart)
	})

	const cookieHelp =
		'くり返し表示されるときは、お使いのブラウザ本体の設定でCookieを許可してください。'
	const blockerHelp =
		'続くときは、広告ブロックなどの機能をオフにするか、別のブラウザでお試しください。'
	const browserHelp =
		'ログインできないときは、SafariやChromeなどのブラウザで、このページを開き直してください。'
	const supportBrowserHelp =
		'Googleの認証画面へ進めないときは、SafariやChromeなどのブラウザで、届いた本人確認リンクを開き直してください。'

	it.each([
		['oauth_state_invalid', true],
		['oauth_transaction_expired', false],
		['oauth_denied', false],
		['oauth_scope_insufficient', false],
		['channel_unavailable', false],
		['channel_ambiguous', false],
		['oauth_failed', false],
	])(
		'suggests allowing cookies on the login page only when they may be the cause (%s)',
		async (code, expected) => {
			const { session } = sessionFixture()
			const { services } = consentFixture()
			const runtime = makeRuntime(session, async () => status(false))
			await renderApp({ entry: `/login?error=${code}`, runtime, services })
			await flush()
			const alert = document.querySelector('main [role="alert"]')
			expect(alert?.textContent).toBeTruthy()
			expect(alert?.textContent?.includes(cookieHelp)).toBe(expected)
			expect(mainText()).not.toContain(blockerHelp)
			expect(mainText()).toContain(browserHelp)
		},
	)

	it.each([
		{ code: 'APP_CHECK_REQUIRED', http: 403, online: true, expected: true },
		{ code: 'no response', http: 0, online: true, expected: true },
		{ code: 'TEMPORARY_UNAVAILABLE', http: 503, online: true, expected: false },
		{
			code: 'no response',
			http: 0,
			online: false,
			expected: false,
		},
		{ code: 'RATE_LIMITED', http: 429, online: true, expected: false },
		{
			code: 'POLICY_VERSION_OUTDATED',
			http: 409,
			online: true,
			expected: false,
		},
		{ code: 'INTERNAL_ERROR', http: 500, online: true, expected: false },
	])(
		'suggests turning off blockers after a failed start only when it may help ($code, online: $online)',
		async ({ code, http, online, expected }) => {
			const onLine = vi
				.spyOn(navigator, 'onLine', 'get')
				.mockReturnValue(online)
			try {
				for (const entry of [
					'/login',
					`/login?supportChallenge=${'c'.repeat(64)}`,
				]) {
					const { session } = sessionFixture()
					const { services } = consentFixture()
					const runtime = makeRuntime(session, async (path) => {
						if (path === '/api/public/mypage-status') return status(false)
						// httpが0の行は、応答が届かない失敗を表す。
						if (http === 0) throw new TypeError('Failed to fetch')
						return failure(code, http)
					})
					await renderApp({ entry, runtime, services })
					await flush()
					expect(mainText()).not.toContain(blockerHelp)
					for (const consent of document.querySelectorAll<HTMLInputElement>(
						'main input[type="checkbox"]',
					))
						await act(async () => consent.click())
					await act(async () =>
						document
							.querySelector<HTMLButtonElement>('main button.primary')
							?.click(),
					)
					await flush()
					const alert = document.querySelector('main [role="alert"]')
					expect(alert?.textContent).toBeTruthy()
					expect(alert?.textContent?.includes(blockerHelp)).toBe(expected)
					unmountApp()
				}
			} finally {
				onLine.mockRestore()
			}
		},
	)

	it('points to the connection before blockers when starting a login times out', async () => {
		const expired = new AbortController()
		const timeout = vi
			.spyOn(AbortSignal, 'timeout')
			.mockImplementation((ms) =>
				ms === 20_000 ? expired.signal : new AbortController().signal,
			)
		try {
			const { session } = sessionFixture()
			const { services } = consentFixture()
			const runtime = makeRuntime(session, async (path) =>
				path === '/api/public/mypage-status'
					? status(false)
					: new Promise<Response>(() => {}),
			)
			await renderApp({ entry: '/login', runtime, services })
			await flush()
			for (const consent of document.querySelectorAll<HTMLInputElement>(
				'main input[type="checkbox"]',
			))
				await act(async () => consent.click())
			await act(async () => button('YouTubeでログイン')?.click())
			await flush()
			expect(document.querySelector('main [role="alert"]')).toBeNull()
			await act(async () => expired.abort())
			await flush()
			expect(
				document.querySelector('main [role="alert"]')?.textContent,
			).toContain(
				'接続に時間がかかり、手続きを始められませんでした。通信状況を確認して、もう一度お試しください。',
			)
			expect(button('YouTubeでログイン')?.disabled).toBe(false)
		} finally {
			timeout.mockRestore()
		}
	})

	it('does not suggest turning off blockers for a support request during maintenance', async () => {
		const { session } = sessionFixture()
		const { services } = consentFixture()
		const runtime = makeRuntime(session, async (path) =>
			path === '/api/public/mypage-status'
				? status(false)
				: failure('MAINTENANCE_ACTIVE', 503),
		)
		await renderApp({
			entry: `/login?supportChallenge=${'c'.repeat(64)}`,
			runtime,
			services,
		})
		await flush()
		await act(async () => button('同意して本人確認を始める')?.click())
		await flush()
		expect(document.querySelector('main [role="alert"]')).toBeTruthy()
		expect(mainText()).not.toContain(blockerHelp)
	})

	it('tells a support visitor to reopen the request link in a browser, unless the link is invalid', async () => {
		const { session } = sessionFixture()
		const { services } = consentFixture()
		const runtime = makeRuntime(session, async () => status(false))
		const router = await renderApp({
			entry: `/login?supportChallenge=${'c'.repeat(64)}`,
			runtime,
			services,
		})
		await flush()
		expect(mainText()).toContain(supportBrowserHelp)
		expect(mainText()).not.toContain(browserHelp)
		await act(async () => {
			await router.navigate({ to: '/login', search: { supportInvalid: true } })
		})
		await flush()
		expect(mainText()).toContain('本人確認リンクが無効です。')
		expect(mainText()).not.toContain(supportBrowserHelp)
	})

	it('stops telling a support visitor to reopen a link that the server rejected', async () => {
		const { session } = sessionFixture()
		const { services } = consentFixture()
		const runtime = makeRuntime(session, async (path) =>
			path === '/api/public/mypage-status'
				? status(false)
				: failure('SUPPORT_CHALLENGE_INVALID', 400),
		)
		await renderApp({
			entry: `/login?supportChallenge=${'c'.repeat(64)}`,
			runtime,
			services,
		})
		await flush()
		expect(mainText()).toContain(supportBrowserHelp)
		await act(async () => button('同意して本人確認を始める')?.click())
		await flush()
		expect(mainText()).toContain('新しいリンクをご依頼ください。')
		expect(mainText()).not.toContain(supportBrowserHelp)
	})

	it.each(['LOGIN_UNAVAILABLE', 'SUPPORTED_BROWSER_REQUIRED'])(
		'does not add the browser help when login cannot start at all (%s)',
		async (unavailable) => {
			const { services } = consentFixture()
			activeRuntime = new BrowserRuntime(
				null,
				{ privacy: 'p1', terms: 't1' },
				async () => status(false),
				unavailable,
			)
			await renderApp({ entry: '/login', runtime: activeRuntime, services })
			await flush()
			expect(document.querySelector('main [role="alert"]')).toBeTruthy()
			expect(mainText()).not.toContain(browserHelp)
		},
	)

	it.each([
		{
			code: 'SERVICE_ACCESS_RESTRICTED',
			heading: 'サービスの利用を制限しています',
			guidance:
				'利用制限や連携の解除については、お問い合わせからご連絡ください。',
		},
		{
			code: 'DATA_DELETION_IN_PROGRESS',
			heading: '保存データの削除手続き中です',
			guidance: '手続きについては、お問い合わせからご連絡ください。',
		},
	])(
		'turns $code into the public notice without private data',
		async ({ code, heading, guidance }) => {
			const { session } = sessionFixture()
			const { port, services } = consentFixture()
			const request = vi.fn<typeof fetch>(async (path) => {
				if (path === '/api/public/mypage-status') return status(false)
				if (path === '/api/auth/youtube/channel')
					return Response.json({ error: { code } }, { status: 403 })
				throw new Error(`unexpected request: ${String(path)}`)
			})
			const runtime = makeRuntime(session, request)
			await renderApp({
				entry: '/login/channel-confirm',
				runtime,
				services,
			})
			await flush()
			expect(document.querySelector('main h1')?.textContent).toBe(heading)
			expect(
				document.querySelector('main [role="alert"]')?.textContent,
			).toContain(guidance)
			expect(document.body.textContent).toContain('別のチャンネルでログイン')
			expect(document.body.textContent).not.toContain(
				'このチャンネルでログイン',
			)
			expect(runtime.memory.getSnapshot()).toMatchObject({
				phase: 'restricted',
				data: null,
				error: code,
			})
			expect(port.send).not.toHaveBeenCalled()
		},
	)

	it('explains the restriction on the login page to a visitor choosing another channel', async () => {
		const { session } = sessionFixture()
		const { services } = consentFixture()
		const runtime = makeRuntime(session, async () => status(false))
		await renderApp({ entry: '/login', runtime, services })
		await flush()
		await act(async () => {
			runtime.memory.restrict('SERVICE_ACCESS_RESTRICTED')
		})
		expect(mainText()).toContain(
			'現在のチャンネルではマイページを利用できません。',
		)
	})

	it.each([
		[
			'SUPPORTED_BROWSER_REQUIRED',
			'このブラウザではログインを開始できません。',
		],
		['LOGIN_UNAVAILABLE', '現在ログインをご利用いただけません。'],
	])('explains why login cannot start for %s', async (unavailable, text) => {
		activeRuntime = new BrowserRuntime(
			null,
			{ privacy: 'p1', terms: 't1' },
			async () => status(false),
			unavailable,
		)
		await renderApp({
			entry: '/login',
			runtime: activeRuntime,
			services: consentFixture().services,
		})
		await flush()
		expect(
			document.querySelector('main [role="alert"]')?.textContent,
		).toContain(text)
	})

	it.each([
		{ scene: 'on the login page', entry: '/mypage' },
		{ scene: 'on the restriction notice', entry: '/login/channel-confirm' },
	])(
		'completes a failed logout with the retry button $scene',
		async ({ entry }) => {
			const { session, setUID } = sessionFixture()
			setUID('synthetic')
			vi.mocked(session.signOut).mockRejectedValueOnce(new Error('synthetic'))
			const request = vi.fn<typeof fetch>(async (path) => {
				if (path === '/api/public/mypage-status') return status(false)
				if (path === '/api/auth/session/complete')
					return new Response(null, { status: 204 })
				if (path === '/api/mypage') return Response.json(fixture)
				if (path === '/api/auth/youtube/channel')
					return failure('SERVICE_ACCESS_RESTRICTED', 403)
				throw new Error(`unexpected request: ${String(path)}`)
			})
			const runtime = makeRuntime(session, request)
			await renderApp({ entry, runtime, services: consentFixture().services })
			await flush(20)
			await act(async () => {
				await runtime.memory.logout()
			})
			await flush()
			expect(session.currentUID()).toBe('synthetic')
			await act(async () => {
				button('ログアウトを再試行')?.click()
			})
			await flush()
			expect(session.currentUID()).toBeNull()
			expect(button('ログアウトを再試行')).toBeNull()
		},
	)

	it('starts analytics when the visitor allows it in the consent banner', async () => {
		const { port, services, values } = consentFixture()
		const runtime = makeRuntime(sessionFixture().session, vi.fn<typeof fetch>())
		await renderApp({ entry: '/', runtime, services })
		await act(async () => {
			button('許可する')?.click()
		})
		expect(values.get(consentKey)).toBe('granted')
		expect(port.start).toHaveBeenCalledOnce()
		expect(button('許可する')).toBeNull()
	})

	it('tells the visitor in the cookie dialog when the choice could not be saved', async () => {
		const services = createPrivacy(
			new ConsentStore(null),
			consentFixture().port,
		)
		const runtime = makeRuntime(sessionFixture().session, vi.fn<typeof fetch>())
		await renderApp({ entry: '/', runtime, services })
		await act(async () => {
			button('許可しない')?.click()
		})
		await act(async () => {
			button('Cookie設定')?.click()
		})
		expect(
			document.querySelector('dialog [role="alert"]')?.textContent,
		).toContain('設定を保存できませんでした。')
	})

	it('applies the consent banner and the cookie dialog switch without analytics before consent', async () => {
		const { session } = sessionFixture()
		const { port, services, values } = consentFixture()
		const request = vi.fn<typeof fetch>(async () => {
			throw new Error('public home must not call the API')
		})
		const runtime = makeRuntime(session, request)
		await renderApp({ entry: '/', runtime, services })
		await flush()
		expect(request).not.toHaveBeenCalled()
		expect(document.body.textContent).toContain(
			'サイトをもっと使いやすくするために',
		)
		await act(async () => {
			button('許可しない')?.click()
		})
		expect(document.body.textContent).not.toContain(
			'サイトをもっと使いやすくするために',
		)
		expect(values.get(consentKey)).toBe('denied')
		expect(port.start).not.toHaveBeenCalled()
		await act(async () => {
			button('Cookie設定')?.click()
		})
		const dialog = document.querySelector<HTMLDialogElement>('dialog')
		expect(dialog?.open).toBe(true)
		expect(document.body.textContent).toContain('アクセス解析を許可')
		const consentSwitch = document.querySelector<HTMLInputElement>(
			'dialog input[type="checkbox"]',
		)
		expect(consentSwitch?.getAttribute('aria-checked')).toBe('false')
		await act(async () => {
			consentSwitch?.click()
		})
		expect(values.get(consentKey)).toBe('granted')
		expect(port.start).toHaveBeenCalledOnce()
		expect(port.send).not.toHaveBeenCalled()
		expect(document.body.textContent).not.toContain(
			'設定を保存できませんでした',
		)
		await act(async () => {
			button('閉じる')?.click()
		})
		expect(document.querySelector('dialog')).toBeNull()
	})

	it.each([
		['プライバシーポリシー', '/privacy'],
		['利用規約', '/terms'],
	])(
		'opens the %s from the login consent without a MyPage entry in the header and returns with back',
		async (text, pathname) => {
			const { session } = sessionFixture()
			const { services } = consentFixture()
			const request = vi.fn<typeof fetch>(async (path) => {
				if (path === '/api/public/mypage-status') return status(false)
				throw new Error(`unexpected request: ${String(path)}`)
			})
			const router = await renderApp({
				entry: '/login',
				runtime: makeRuntime(session, request),
				services,
			})
			await flush()
			const consentLink = [
				...document.querySelectorAll<HTMLAnchorElement>('main a'),
			].find((item) => item.textContent?.trim() === text)
			expect(consentLink).toBeTruthy()
			await act(async () => {
				consentLink?.click()
			})
			await flush()
			expect(router.state.location.pathname).toBe(pathname)
			// 概要欄から開かれるページなので、Phase 1 まではヘッダーにマイページへの入口を出さない。
			const header = document.querySelector('.site-header')
			expect(header?.textContent).toContain('オンライン作業部屋')
			expect(header?.textContent).not.toContain('マイページ')
			expect(header?.querySelector('a')).toBeNull()
			// ログインの同意の画面へは、ブラウザーの「戻る」でそのまま戻れる。
			await act(async () => {
				router.history.back()
			})
			await flush()
			expect(router.state.location.pathname).toBe('/login')
			expect(button('YouTubeでログイン')).toBeTruthy()
			expect(document.querySelector('.site-header a')).toBeTruthy()
		},
	)

	it.each(['/Privacy', '/TERMS', '/privacy/', '/Terms/'])(
		'hides the MyPage entry on every path the router matches to a policy page: %s',
		async (entry) => {
			const { session } = sessionFixture()
			const { services } = consentFixture()
			const request = vi.fn<typeof fetch>(async (path) => {
				if (path === '/api/public/mypage-status') return status(false)
				throw new Error(`unexpected request: ${String(path)}`)
			})
			const router = await renderApp({
				entry,
				runtime: makeRuntime(session, request),
				services,
			})
			await flush()
			expect(
				router.state.matches.some(
					(match) => match.routeId === '/privacy' || match.routeId === '/terms',
				),
			).toBe(true)
			const header = document.querySelector('.site-header')
			expect(header?.textContent).toContain('オンライン作業部屋')
			expect(header?.textContent).not.toContain('マイページ')
			expect(header?.querySelector('a')).toBeNull()
		},
	)

	it.each([
		{ scene: 'reopens the page', rejectedBy: '/api/auth/session/complete' },
		{ scene: 'keeps the page open', rejectedBy: '/api/mypage' },
	])(
		'asks an account that consented to an older privacy policy version to consent again when it $scene, then shows its data',
		async ({ rejectedBy }) => {
			const { session, setUID } = sessionFixture()
			setUID('synthetic')
			const { services } = consentFixture()
			// 直前に本番で公開した版（v3）に同意済みのアカウント。サーバーは同意版が現在の版と違う間、個人データを返さない。
			const consented = { privacy: 'v3', terms: POLICY_VERSIONS.terms }
			expect(consented.privacy).not.toBe(POLICY_VERSIONS.privacy)
			const startBodies: unknown[] = []
			const request = vi.fn<typeof fetch>(async (path, init) => {
				if (path === '/api/public/mypage-status') return status(false)
				if (
					path === rejectedBy &&
					(consented.privacy !== POLICY_VERSIONS.privacy ||
						consented.terms !== POLICY_VERSIONS.terms)
				)
					return Response.json(
						{ error: { code: 'PRIVACY_RECONSENT_REQUIRED' } },
						{ status: 403 },
					)
				if (path === '/api/mypage') return Response.json(fixture)
				if (path === '/api/auth/youtube/start') {
					startBodies.push(JSON.parse(String(init?.body)))
					return Response.json(
						{ error: { code: 'TEMPORARY_UNAVAILABLE' } },
						{ status: 503 },
					)
				}
				if (path === '/api/auth/youtube/channel')
					return Response.json({
						purpose: 'login',
						displayName: 'Synthetic channel',
						handle: '@synthetic',
						avatarUrl: null,
						confirmationRef: 'a'.repeat(64),
					})
				if (path === '/api/auth/youtube/confirm')
					return Response.json({
						purpose: 'login',
						customToken: 'synthetic-custom',
					})
				if (path === '/api/auth/session/complete')
					return new Response(null, { status: 204 })
				throw new Error(`unexpected request: ${String(path)}`)
			})
			activeRuntime = new BrowserRuntime(
				session,
				{ ...POLICY_VERSIONS },
				request,
			)
			const router = await renderApp({
				entry: '/mypage',
				runtime: activeRuntime,
				services,
			})
			await flush(20)
			// 旧版の同意では個人データを出さず、ログアウトして再同意の画面へ戻す。
			expect(session.signOut).toHaveBeenCalledTimes(1)
			expect(document.body.textContent).not.toContain('おかえりなさい')
			expect(document.body.textContent).not.toContain('読書')
			expect(document.body.textContent).toContain(
				'プライバシーポリシーまたは利用規約が更新されています。',
			)
			const start = button('YouTubeでログイン')
			expect(start?.disabled).toBe(true)
			const consents = [
				...document.querySelectorAll<HTMLInputElement>(
					'main input[type="checkbox"]',
				),
			]
			expect(consents.map((item) => item.checked)).toEqual([false, false])
			for (const consent of consents)
				await act(async () => {
					consent.click()
				})
			expect(start?.disabled).toBe(false)
			await act(async () => {
				start?.click()
			})
			await flush()
			// 同意の操作では、現在の版をサーバーへ送る。
			expect(startBodies).toEqual([
				{
					privacyPolicyVersion: POLICY_VERSIONS.privacy,
					privacyAccepted: true,
					termsVersion: POLICY_VERSIONS.terms,
					termsAccepted: true,
				},
			])
			// サーバーが現在の版の同意を記録した後は、同じアカウントで個人データを表示できる。
			consented.privacy = POLICY_VERSIONS.privacy
			await act(async () => {
				await router.navigate({ to: '/login/channel-confirm' })
			})
			await flush()
			await act(async () => {
				button('このチャンネルでログイン')?.click()
			})
			await flush(20)
			expect(router.state.location.pathname).toBe('/mypage')
			expect(document.body.textContent).toContain('おかえりなさい。')
			expect(document.body.textContent).toContain('読書')
		},
	)

	it.each([
		{ entry: '/login/', text: 'マイページへログイン', uid: null },
		{ entry: '/Login', text: 'マイページへログイン', uid: null },
		{ entry: '/mypage/', text: 'おかえりなさい。', uid: 'synthetic' },
		{ entry: '/MyPage', text: 'おかえりなさい。', uid: 'synthetic' },
		{ entry: '/Mypage/Account/', text: 'アカウント管理', uid: 'synthetic' },
		{ entry: '/MyPage//Account', text: 'アカウント管理', uid: 'synthetic' },
	])(
		'opens the same page once for every path the router matches: $entry',
		async ({ entry, text, uid }) => {
			const { session, setUID } = sessionFixture()
			setUID(uid)
			const request = vi.fn<typeof fetch>(async (path) => {
				if (path === '/api/public/mypage-status') return status(false)
				if (path === '/api/auth/session/complete')
					return new Response(null, { status: 204 })
				if (path === '/api/mypage') return Response.json(fixture)
				throw new Error(`unexpected request: ${String(path)}`)
			})
			await renderApp({
				entry,
				runtime: makeRuntime(session, request),
				services: consentFixture().services,
			})
			await flush(20)
			expect(document.body.textContent).toContain(text)
			expect(document.querySelectorAll('header')).toHaveLength(1)
			expect(document.querySelectorAll('footer')).toHaveLength(1)
		},
	)

	it.each([
		'/login/',
		'/Login',
		'/mypage/',
		'/MyPage',
		'/Mypage/Account/',
		'/MyPage//Account',
	])(
		'keeps the maintenance gate for every path the router matches: %s',
		async (entry) => {
			const { session, setUID } = sessionFixture()
			setUID('synthetic')
			const request = vi.fn<typeof fetch>(async (path) => {
				if (path === '/api/public/mypage-status') return status(true)
				throw new Error(`unexpected request: ${String(path)}`)
			})
			const router = await renderApp({
				entry,
				runtime: makeRuntime(session, request),
				services: consentFixture().services,
			})
			await flush(20)
			expect(router.state.location.pathname).toBe('/maintenance')
			expect(document.body.textContent).toContain('ただいまメンテナンス中です')
			expect(request.mock.calls.map(([path]) => path)).toEqual([
				'/api/public/mypage-status',
			])
		},
	)

	it.each(['/MyPage/nope', '/MyPage/日本語', '/Login/nope'])(
		'shows the not-found page for a path the router does not match, even during maintenance: %s',
		async (entry) => {
			const { session, setUID } = sessionFixture()
			setUID('synthetic')
			const request = vi.fn<typeof fetch>(async (path) => {
				if (path === '/api/public/mypage-status') return status(true)
				throw new Error(`unexpected request: ${String(path)}`)
			})
			const router = await renderApp({
				entry,
				runtime: makeRuntime(session, request),
				services: consentFixture().services,
			})
			await flush(20)
			expect(router.state.location.pathname).not.toBe('/maintenance')
			expect(document.body.textContent).toContain('ページが見つかりません')
			expect(request).not.toHaveBeenCalled()
		},
	)

	it.each(['/mypage', '/login', '/mypage/account'])(
		'keeps the saved login when its check fails temporarily at %s and recovers with the retry button',
		async (entry) => {
			vi.useFakeTimers()
			try {
				const { session, setUID } = sessionFixture()
				setUID('synthetic')
				const { services } = consentFixture()
				let available = false
				let checking: Promise<void> | null = null
				const request = vi.fn<typeof fetch>(async (path) => {
					if (path === '/api/public/mypage-status') return status(false)
					if (path === '/api/auth/session/complete') {
						await checking
						if (!available) throw new TypeError('synthetic offline')
						return new Response(null, { status: 204 })
					}
					if (String(path).startsWith('/api/mypage'))
						return Response.json(fixture)
					throw new Error(`unexpected request: ${String(path)}`)
				})
				const runtime = makeRuntime(session, request)
				const router = await renderApp({ entry, runtime, services })
				await act(async () => {
					await vi.advanceTimersByTimeAsync(5_000)
				})
				expect(session.signOut).not.toHaveBeenCalled()
				expect(router.state.location.pathname).toBe(entry)
				expect(document.querySelector('main h1')?.textContent).toBe(
					'ログイン状態を確認できませんでした',
				)
				expect(document.body.textContent).not.toContain('読書')
				expect(button('ログアウト')).toBeTruthy()
				// 再失敗と、待ち時間中に押したときの案内を、同じ通知用の要素で伝える。
				const note = document.querySelector('main section [role="status"]')
				expect(note?.textContent).toBe('')
				// 確認中も失敗した後も、操作していたボタンにフォーカスを残す。
				let release = () => {}
				checking = new Promise((resolve) => {
					release = resolve
				})
				const retry = button('再試行')
				retry?.focus()
				await act(async () => {
					retry?.click()
				})
				expect(note?.textContent).toBe('確認しています…')
				expect(retry?.getAttribute('aria-disabled')).toBe('true')
				// ブラウザは、disabledになったボタンからフォーカスを外す。
				expect(retry?.disabled).toBe(false)
				release()
				await flush(20)
				expect(document.activeElement).toBe(retry)
				expect(retry?.getAttribute('aria-disabled')).toBe('false')
				expect(note?.textContent).toBe('まだ確認できませんでした。')
				const requested = request.mock.calls.length
				await act(async () => {
					button('再試行')?.click()
				})
				await flush(20)
				expect(request.mock.calls).toHaveLength(requested)
				expect(note?.textContent).toBe(
					'まだ確認できません。少し待ってから、もう一度お試しください。',
				)
				expect(note?.isConnected).toBe(true)
				await act(async () => {
					await vi.advanceTimersByTimeAsync(2_000)
				})
				available = true
				await act(async () => {
					button('再試行')?.click()
				})
				await flush(20)
				expect(document.body.textContent).not.toContain(
					'ログイン状態を確認できませんでした',
				)
				expect(router.state.location.pathname).toBe(
					entry === '/mypage/account' ? entry : '/mypage',
				)
			} finally {
				vi.useRealTimers()
			}
		},
	)

	it.each([
		{ code: 'AUTH_REQUIRED', httpStatus: 401 },
		{ code: 'WEB_ACCOUNT_REQUIRED', httpStatus: 409 },
	])(
		'explains on the login page why $code ended the saved login',
		async ({ code, httpStatus }) => {
			const { session, setUID } = sessionFixture()
			setUID('synthetic')
			const { services } = consentFixture()
			const request = vi.fn<typeof fetch>(async (path) => {
				if (path === '/api/public/mypage-status') return status(false)
				if (path === '/api/auth/session/complete')
					return Response.json({ error: { code } }, { status: httpStatus })
				throw new Error(`unexpected request: ${String(path)}`)
			})
			const runtime = makeRuntime(session, request)
			const router = await renderApp({ entry: '/mypage', runtime, services })
			await flush(20)
			expect(session.signOut).toHaveBeenCalledOnce()
			expect(router.state.location.pathname).toBe('/login')
			expect(document.querySelector('main [role="alert"]')?.textContent).toBe(
				'ログインの有効期限が切れたか、ログイン状態が解除されました。もう一度ログインしてください。',
			)
		},
	)

	it.each([
		['oauth_denied', 'Googleでの確認がキャンセルされました。'],
		['oauth_scope_insufficient', '許可がオフになっていました。'],
		['channel_unavailable', 'YouTubeチャンネルを確認できませんでした。'],
		['channel_ambiguous', 'YouTubeチャンネルを1つに特定できませんでした。'],
		['oauth_transaction_expired', '手続きの有効期限が切れました。'],
		['oauth_state_invalid', '別の画面でやり直されています。'],
		['oauth_failed', 'ログインを完了できませんでした。'],
		['constructor', 'ログインを完了できませんでした。'],
	])('explains the login failure %s without its code', async (code, text) => {
		const { session } = sessionFixture()
		const { services } = consentFixture()
		const runtime = makeRuntime(session, async () => status(false))
		await renderApp({ entry: `/login?error=${code}`, runtime, services })
		await flush()
		const alerts = [...document.querySelectorAll('main [role="alert"]')]
		expect(alerts).toHaveLength(1)
		expect(alerts[0]?.textContent).toContain(text)
		expect(document.body.textContent).not.toContain(code)
		expect(button('YouTubeでログイン')).toBeTruthy()
	})

	it('keeps keyboard focus on the login heading after the maintenance check replaces the pending page', async () => {
		const { session } = sessionFixture()
		const { services } = consentFixture()
		let releaseStatus: (response: Response) => void = () => {}
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/public/mypage-status')
				return new Promise<Response>((resolve) => {
					releaseStatus = resolve
				})
			throw new Error(`unexpected request: ${String(path)}`)
		})
		const runtime = makeRuntime(session, request)
		await renderApp({ entry: '/', runtime, services })
		await flush()
		await act(async () => {
			link('マイページへ')?.click()
		})
		await flush()
		expect(document.activeElement?.textContent).toBe(
			'マイページの状態を確認しています',
		)
		await act(async () => {
			releaseStatus(status(false))
		})
		await flush()
		expect(document.activeElement?.tagName).toBe('H1')
		expect(document.activeElement?.textContent).toBe('マイページへログイン')
	})

	it('moves focus to the heading when the page, still waiting for the sign-in state, finally shows its content', async () => {
		const { session, setUID } = sessionFixture()
		setUID('synthetic')
		const subscribe = session.subscribe
		let releaseAuth = () => {}
		const authKnown = new Promise<void>((resolve) => {
			releaseAuth = resolve
		})
		// 認証の知らせが後から届く（本物の Firebase と同じ）。
		session.subscribe = (listener) => {
			let unsubscribe = () => {}
			let closed = false
			void authKnown.then(() => {
				if (!closed) unsubscribe = subscribe(listener)
			})
			return () => {
				closed = true
				unsubscribe()
			}
		}
		const { services } = consentFixture()
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/public/mypage-status') return status(false)
			if (path === '/api/auth/session/complete')
				return new Response(null, { status: 204 })
			if (String(path).startsWith('/api/mypage')) return Response.json(fixture)
			throw new Error(`unexpected request: ${String(path)}`)
		})
		const runtime = makeRuntime(session, request)
		const router = await renderApp({ entry: '/', runtime, services })
		await flush()
		await act(async () => {
			await router.navigate({ to: '/mypage/account' })
		})
		await flush()
		// 状態を確認中は、見出しのない main にフォーカスがある。
		expect(document.activeElement?.tagName).toBe('MAIN')
		expect(document.querySelector('main h1')).toBeNull()
		await act(async () => {
			releaseAuth()
		})
		await flush(20)
		expect(document.querySelector('main h1')?.textContent).toBe(
			'アカウント管理',
		)
		expect(document.activeElement).toBe(document.querySelector('main h1'))
	})

	it('does not let the previous page keep watching for focus once a hash link or history step changes the page', async () => {
		const { session } = sessionFixture()
		const { services } = consentFixture()
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/public/mypage-status')
				return new Promise<Response>(() => {})
			throw new Error(`unexpected request: ${String(path)}`)
		})
		const runtime = makeRuntime(session, request)
		const router = await renderApp({ entry: '/', runtime, services })
		await flush()
		await act(async () => {
			link('マイページへ')?.click()
		})
		await flush()
		expect(document.activeElement?.textContent).toBe(
			'マイページの状態を確認しています',
		)
		await act(async () => {
			await router.navigate({ to: '/privacy', hash: 'contact' })
		})
		await flush()
		expect(router.state.location.pathname).toBe('/privacy')
		expect(document.activeElement).toBe(document.body)
	})

	it('gates the private route behind maintenance and returns to the public home after recheck', async () => {
		const { session, setUID } = sessionFixture()
		setUID('synthetic')
		const { port, services } = consentFixture()
		let maintenanceEnabled = true
		const request = vi.fn<typeof fetch>(async (path) => {
			if (path === '/api/public/mypage-status')
				return status(maintenanceEnabled)
			throw new Error(`unexpected request: ${String(path)}`)
		})
		const runtime = makeRuntime(session, request)
		const router = await renderApp({ entry: '/mypage', runtime, services })
		await flush()
		expect(document.body.textContent).toContain('ただいまメンテナンス中です')
		expect(document.body.textContent).not.toContain('おかえりなさい')
		expect(document.body.textContent).not.toContain('読書')
		expect(
			request.mock.calls.every(
				([path]) => path === '/api/public/mypage-status',
			),
		).toBe(true)
		maintenanceEnabled = false
		await act(async () => {
			button('状態を再確認')?.click()
		})
		await flush()
		expect(router.state.location.pathname).toBe('/')
		expect(document.body.textContent).toContain('自分のペースで、少しずつ。')
		expect(request).toHaveBeenCalledTimes(2)
		expect(port.send).not.toHaveBeenCalled()
	})
})
