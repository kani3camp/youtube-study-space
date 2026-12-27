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
	'ただいま画面の更新を反映しています。少し時間をおいてから、ページを開き直してお試しください。'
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

describe('a page opened before the policies were updated', () => {
	it.each([
		{ page: 'login', entry: '/login', api: outdatedStart },
		{
			page: 'channel confirmation',
			entry: '/login/channel-confirm',
			api: outdatedConfirm,
		},
	])(
		'announces the update on the $page page and loads a fresh login page only when asked',
		async ({ entry, api }) => {
			await open(entry, api)
			const { replace } = stubLocation()
			if (entry === '/login') await consentAndStart()
			else await press('このチャンネルでログイン')
			expect(alerts()).toEqual([reloadGuidance])
			expect(replace).not.toHaveBeenCalled()
			await press('ページを再読み込み')
			// 確認の途中の手続きには古い版の同意が残るため、どちらの画面からもログインの開始へ読み込み直す。
			expect(replace).toHaveBeenCalledExactlyOnceWith('/login?logout=true')
		},
	)

	it('keeps offering the reload while it has not been used', async () => {
		await open('/login', outdatedStart)
		await consentAndStart()
		await consentAndStart()
		expect(alerts()).toEqual([reloadGuidance])
		expect(button('ページを再読み込み')).toBeTruthy()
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

		// 新しい版の画面が、さらに次の更新で古くなったときは、あらためて再読み込みを案内する。
		await open('/login', outdatedStart, { privacy: 'p2', terms: 't1' })
		await consentAndStart()
		expect(alerts()).toEqual([reloadGuidance])
		expect(button('ページを再読み込み')).toBeTruthy()
	})

	it('offers the reload again for a later update once a login has completed', async () => {
		await open('/login/channel-confirm', outdatedConfirm)
		stubLocation()
		await press('このチャンネルでログイン')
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

	it.each([
		['PRIVACY_RECONSENT_REQUIRED', 403],
		['POLICY_VERSION_OUTDATED', 503],
	])(
		'does not offer the reload for %s with status %i',
		async (code, status) => {
			await open('/login', { [start]: () => failure(code, status) })
			await consentAndStart()
			expect(alerts()).toHaveLength(1)
			expect(alerts()).not.toContain(reloadGuidance)
			expect(alerts()).not.toContain(waitGuidance)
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
