// @vitest-environment jsdom
import { createMemoryHistory, RouterProvider } from '@tanstack/react-router'
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp } from './app'
import { ConsentStore, createPrivacy } from './privacy'
import { BrowserRuntime, type BrowserSession } from './runtime'

;(globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true
window.scrollTo = () => {}
Element.prototype.scrollIntoView = () => {}

const reloadGuidance =
	'このページを開いた後に、プライバシーポリシーまたは利用規約が更新されました。ページを再読み込みして、新しい内容をご確認ください。'
const waitGuidance =
	'プライバシーポリシーまたは利用規約が更新されました。少し時間をおいてから、ページを開き直してお試しください。'
const restartGuidance =
	'ログインの途中で、プライバシーポリシーまたは利用規約が更新されました。新しい内容を確認して、もう一度ログインしてください。'
const failed =
	'手続きを完了できませんでした。少し待ってから、もう一度お試しください。'
const blockerHelp =
	'続くときは、広告ブロックなどの機能をオフにするか、別のブラウザでお試しください。'
const channel = {
	purpose: 'login',
	displayName: 'Synthetic channel',
	handle: '@synthetic',
	avatarUrl: null,
	confirmationRef: 'a'.repeat(64),
}

let close = () => {}

afterEach(() => {
	close()
	close = () => {}
	vi.unstubAllGlobals()
	vi.restoreAllMocks()
	sessionStorage.clear()
})

function failure(code: string, httpStatus: number) {
	return Response.json({ error: { code } }, { status: httpStatus })
}

// 画面を新しく読み込んだ状態を作る。sessionStorage は同じタブとして引き継ぐ。
async function open(
	entry: string,
	api: Record<string, () => Response>,
	policy = { privacy: 'p1', terms: 't1' },
) {
	close()
	let uid: string | null = null
	const listeners = new Set<(uid: string | null) => void>()
	const setUID = (next: string | null) => {
		uid = next
		for (const listener of listeners) listener(next)
	}
	const session: BrowserSession = {
		currentUID: () => uid,
		idToken: async () => 'synthetic-id',
		appCheck: async () => 'synthetic-app',
		subscribe: (listener) => {
			listeners.add(listener)
			listener(uid)
			return () => {
				listeners.delete(listener)
			}
		},
		recheck: async () => uid,
		signIn: async () => {
			setUID('synthetic')
			return 'synthetic'
		},
		signOut: async () => setUID(null),
	}
	const request = vi.fn<typeof fetch>(async (path) => {
		if (path === '/api/public/mypage-status')
			return Response.json({ maintenanceEnabled: false })
		const respond = api[String(path)]
		if (!respond) throw new Error(`unexpected request: ${String(path)}`)
		return respond()
	})
	const runtime = new BrowserRuntime(session, policy, request)
	const container = document.createElement('div')
	document.body.appendChild(container)
	const root: Root = createRoot(container)
	close = () => {
		act(() => root.unmount())
		container.remove()
		runtime.memory.dispose()
	}
	const router = createApp(
		runtime,
		createMemoryHistory({ initialEntries: [entry] }),
		createPrivacy(new ConsentStore(null)),
	)
	await act(async () => {
		root.render(<RouterProvider router={router} />)
	})
	await flush()
	return router
}

async function flush(rounds = 20) {
	for (let i = 0; i < rounds; i++)
		await act(async () => {
			await Promise.resolve()
		})
}

function button(text: string) {
	return (
		[...document.querySelectorAll<HTMLButtonElement>('main button')].find(
			(item) => item.textContent === text,
		) ?? null
	)
}

async function press(text: string) {
	const target = button(text)
	expect(target, text).toBeTruthy()
	await act(async () => {
		target?.click()
	})
	await flush()
}

async function consentAndStart() {
	await act(async () => {
		for (const consent of document.querySelectorAll<HTMLInputElement>(
			'main input[type="checkbox"]',
		))
			if (!consent.checked) consent.click()
	})
	await press('YouTubeでログイン')
}

function alerts() {
	return [...document.querySelectorAll('main [role="alert"]')].map(
		(item) => item.textContent,
	)
}

function stubLocation() {
	const replace = vi.fn()
	const assign = vi.fn()
	vi.stubGlobal('location', { replace, assign })
	return { replace, assign }
}

const start = '/api/auth/youtube/start'
const confirm = '/api/auth/youtube/confirm'
const outdated = () => failure('POLICY_VERSION_OUTDATED', 409)
const outdatedStart = { [start]: outdated }
const outdatedConfirm = {
	'/api/auth/youtube/channel': () => Response.json(channel),
	[confirm]: outdated,
}

function restartLinks() {
	return [...document.querySelectorAll('main a')].filter(
		(item) => item.textContent === 'ログインからやり直す',
	)
}

describe('a login page opened before the policies were updated', () => {
	it('announces the update and loads a fresh login page only when asked', async () => {
		await open('/login', outdatedStart)
		const { replace } = stubLocation()
		await consentAndStart()
		expect(alerts()).toEqual([reloadGuidance])
		expect(replace).not.toHaveBeenCalled()
		await press('ページを再読み込み')
		expect(replace).toHaveBeenCalledExactlyOnceWith('/login?logout=true')
	})

	it('leaves the reload as the only available action until the page is opened again', async () => {
		await open('/login', outdatedStart)
		await consentAndStart()
		expect(button('YouTubeでログイン')?.disabled).toBe(true)
		expect(button('ページを再読み込み')?.disabled).toBe(false)

		// 使わなかった再読み込みは、開き直した画面でもう一度案内する。
		await open('/login', outdatedStart)
		await consentAndStart()
		expect(alerts()).toEqual([reloadGuidance])
		expect(button('ページを再読み込み')).toBeTruthy()
	})

	it('makes the login available again when the page is restored from the back/forward cache', async () => {
		await open('/login', outdatedStart)
		await consentAndStart()
		await act(async () => {
			window.dispatchEvent(new Event('pagehide'))
			window.dispatchEvent(new Event('pageshow'))
		})
		await flush()
		expect(alerts()).toEqual([])
		expect(button('YouTubeでログイン')?.disabled).toBe(false)
	})

	it('asks to wait instead of reloading again when the reloaded page still has the same version', async () => {
		await open('/login', outdatedStart)
		stubLocation()
		await consentAndStart()
		await press('ページを再読み込み')
		expect(Object.values({ ...sessionStorage })).toEqual(['p1:t1'])
		vi.unstubAllGlobals()

		await open('/login?logout=true', outdatedStart)
		await consentAndStart()
		expect(alerts()).toEqual([waitGuidance])
		expect(button('ページを再読み込み')).toBeNull()
		expect(button('YouTubeでログイン')?.disabled).toBe(true)

		// 新しい版の画面が、さらに次の更新で古くなったときは、あらためて再読み込みを案内する。
		await open('/login', outdatedStart, { privacy: 'p2', terms: 't1' })
		await consentAndStart()
		expect(alerts()).toEqual([reloadGuidance])
		expect(button('ページを再読み込み')).toBeTruthy()
	})

	it('offers the reload again for a later update once a login has completed', async () => {
		await open('/login', outdatedStart)
		stubLocation()
		await consentAndStart()
		await press('ページを再読み込み')
		vi.unstubAllGlobals()

		const router = await open('/login/channel-confirm', {
			'/api/auth/youtube/channel': () => Response.json(channel),
			[confirm]: () =>
				Response.json({ purpose: 'login', customToken: 'synthetic-custom' }),
			'/api/auth/session/complete': () => new Response(null, { status: 204 }),
			'/api/mypage': () => failure('TEMPORARY_UNAVAILABLE', 503),
		})
		await press('このチャンネルでログイン')
		expect(router.state.location.pathname).toBe('/mypage')

		await open('/login', outdatedStart)
		await consentAndStart()
		expect(alerts()).toEqual([reloadGuidance])
	})

	it.each(['getItem', 'setItem'] as const)(
		'asks to reopen the page without a reload button when sessionStorage.%s is unusable',
		async (method) => {
			vi.spyOn(Storage.prototype, method).mockImplementation(() => {
				throw new DOMException('blocked', 'SecurityError')
			})
			await open('/login', outdatedStart)
			await consentAndStart()
			// 再読み込みしたことを覚えられないため、同じ案内を繰り返さない文面にする。
			expect(alerts()).toEqual([waitGuidance])
			expect(button('ページを再読み込み')).toBeNull()
		},
	)

	it('keeps sending a support verification back to its request link', async () => {
		await open(`/login?supportChallenge=${'b'.repeat(64)}`, outdatedStart)
		await press('同意して本人確認を始める')
		expect(alerts()).toEqual([
			'プライバシーポリシーまたは利用規約が更新されています。届いた本人確認リンクをもう一度開いてください。開けない場合は、お問い合わせからご連絡ください。',
		])
		expect(button('ページを再読み込み')).toBeNull()
	})
})

// サーバーが比べるのは、ログインを始めたときに保存した同意の版で、確認の画面の版ではない。
describe('a login started before the policies were updated', () => {
	it.each([
		{ storage: 'no reload recorded', record: null },
		{ storage: 'a reload recorded for the same version', record: 'p1:t1' },
	])(
		'offers a fresh login from the channel confirmation with $storage',
		async ({ record }) => {
			const key = 'oss.reloaded-policy.v1'
			if (record) sessionStorage.setItem(key, record)
			await open('/login/channel-confirm', outdatedConfirm)
			const { replace } = stubLocation()
			await press('このチャンネルでログイン')
			expect(alerts()).toEqual([restartGuidance])
			expect(button('ページを再読み込み')).toBeNull()
			expect(restartLinks()).toHaveLength(0)
			expect(replace).not.toHaveBeenCalled()
			await press('ログインからやり直す')
			expect(replace).toHaveBeenCalledExactlyOnceWith('/login?logout=true')
			expect(sessionStorage.getItem(key)).toBe(record)
		},
	)
})

describe('other login failures', () => {
	const offline = () => {
		throw new TypeError('Failed to fetch')
	}
	const cases = [
		{
			reason: 'a network failure',
			respond: offline,
			onStart: failed + blockerHelp,
			onConfirm: failed,
		},
		{
			reason: 'a refused App Check',
			respond: () => failure('APP_CHECK_REQUIRED', 403),
			onStart: failed + blockerHelp,
			onConfirm: failed,
		},
		{
			reason: 'a restricted account',
			respond: () => failure('SERVICE_ACCESS_RESTRICTED', 403),
			onStart: failed,
			onConfirm: null,
		},
		{
			reason: 'a required reconsent',
			respond: () => failure('PRIVACY_RECONSENT_REQUIRED', 403),
			onStart:
				'最新のプライバシーポリシーと利用規約を確認し、もう一度ログインしてください。',
			onConfirm:
				'最新のプライバシーポリシーと利用規約を確認し、もう一度ログインしてください。',
		},
		{
			reason: 'another conflict',
			respond: () => failure('OAUTH_TRANSACTION_CHANGED', 409),
			onStart:
				'確認の有効期限が切れたか、別の画面でやり直されています。ログインからもう一度お試しください。',
			onConfirm:
				'確認の有効期限が切れたか、別の画面でやり直されています。ログインからもう一度お試しください。',
		},
		{
			reason: 'a rate limit',
			respond: () => failure('RATE_LIMITED', 429),
			onStart: 'しばらく待ってから、もう一度お試しください。',
			onConfirm: 'しばらく待ってから、もう一度お試しください。',
		},
		{
			reason: 'a temporary outage',
			respond: () => failure('TEMPORARY_UNAVAILABLE', 503),
			onStart: failed,
			onConfirm: failed,
		},
	]

	it.each(cases)(
		'keep the usual guidance when starting a login meets $reason',
		async ({ respond, onStart }) => {
			await open('/login', { [start]: respond })
			await consentAndStart()
			expect(alerts()).toEqual([onStart])
			expect(button('ページを再読み込み')).toBeNull()
			expect(button('YouTubeでログイン')?.disabled).toBe(false)
		},
	)

	it.each(cases)(
		'keep the usual guidance when confirming a channel meets $reason',
		async ({ respond, onConfirm }) => {
			await open('/login/channel-confirm', {
				...outdatedConfirm,
				[confirm]: respond,
			})
			await press('このチャンネルでログイン')
			if (onConfirm) {
				expect(alerts()).toEqual([onConfirm])
				expect(restartLinks()).toHaveLength(1)
			} else
				expect(document.querySelector('main h1')?.textContent).toBe(
					'サービスの利用を制限しています',
				)
			expect(document.querySelector('main')?.textContent).not.toContain(
				restartGuidance,
			)
			expect(button('ログインからやり直す')).toBeNull()
			expect(button('ページを再読み込み')).toBeNull()
		},
	)
})
