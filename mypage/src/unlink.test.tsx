// @vitest-environment jsdom
import { createMemoryHistory, RouterProvider } from '@tanstack/react-router'
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import fixture from '../../docs/mypage/fixtures/available.json'
import monthFixture from '../../docs/mypage/fixtures/month/current.json'
import { createApp } from './app'
import { RequestError } from './features/mypage/memory'
import { ConsentStore, createPrivacy } from './privacy'
import { BrowserRuntime, type BrowserSession } from './runtime'

;(globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true
window.scrollTo = () => {}

let root: Root | null = null
let container: HTMLElement | null = null
let runtime: BrowserRuntime | null = null

afterEach(async () => {
	await act(async () => root?.unmount())
	container?.remove()
	runtime?.memory.dispose()
	root = null
	container = null
	runtime = null
})

function sessionFixture() {
	let uid: string | null = 'synthetic'
	const listeners = new Set<(uid: string | null) => void>()
	const setUID = (next: string | null) => {
		uid = next
		for (const listener of listeners) listener(next)
	}
	const appCheck = vi.fn(async (_force: boolean) => 'synthetic-app')
	const session: BrowserSession = {
		currentUID: () => uid,
		idToken: async (wanted) => {
			if (uid !== wanted) throw new RequestError(401, 'AUTH_REQUIRED')
			return 'synthetic-id'
		},
		appCheck,
		subscribe: (listener) => {
			listeners.add(listener)
			listener(uid)
			return () => {
				listeners.delete(listener)
			}
		},
		recheck: vi.fn(async () => uid),
		signIn: vi.fn(async () => 'synthetic'),
		signOut: vi.fn(async () => setUID(null)),
	}
	return { session, setUID, appCheck }
}

const failure = (code: string, status: number) =>
	Response.json({ error: { code } }, { status })
const removed = () => new Response(null, { status: 204 })

async function flush(rounds = 20) {
	for (let i = 0; i < rounds; i++)
		await act(async () => {
			await Promise.resolve()
		})
}

async function openAccountPage(
	unlink: (init: RequestInit | undefined) => Response | Promise<Response>,
	page: (path: string) => Response | Promise<Response> = () =>
		Response.json(fixture),
) {
	const { session, setUID, appCheck } = sessionFixture()
	const request = vi.fn<typeof fetch>(async (path, init) => {
		if (path === '/api/public/mypage-status')
			return Response.json({ maintenanceEnabled: false })
		if (path === '/api/auth/session/complete') return removed()
		if (path === '/api/auth/unlink') return unlink(init)
		if (String(path).startsWith('/api/mypage')) return page(String(path))
		throw new Error(`unexpected request: ${String(path)}`)
	})
	const services = createPrivacy(
		new ConsentStore({
			getItem: () => null,
			setItem: () => {},
			removeItem: () => {},
		}),
		{ start: vi.fn(), stop: vi.fn(), send: vi.fn() },
	)
	const current = new BrowserRuntime(
		session,
		{ privacy: 'p1', terms: 't1' },
		request,
	)
	runtime = current
	const router = createApp(
		current,
		createMemoryHistory({ initialEntries: ['/mypage/account'] }),
		services,
	)
	container = document.createElement('div')
	document.body.appendChild(container)
	root = createRoot(container)
	await act(async () => root?.render(<RouterProvider router={router} />))
	await flush()
	const unlinkCalls = () =>
		request.mock.calls.filter(([path]) => path === '/api/auth/unlink')
	return { session, setUID, appCheck, router, runtime: current, unlinkCalls }
}

function button(text: string) {
	return [...document.querySelectorAll<HTMLButtonElement>('button')].find(
		(item) => item.textContent?.trim() === text,
	)
}

async function press(text: string) {
	await act(async () => button(text)?.click())
	await flush()
}

const text = () => document.body.textContent ?? ''

describe('account unlink', () => {
	it('explains what stays, asks once and lets the person stop without a request', async () => {
		const { unlinkCalls } = await openAccountPage(removed)
		expect(text()).toContain('作業履歴や作業時間は消えません')
		await press('連携を解除する')
		expect(document.activeElement?.textContent).toBe('連携を解除しますか？')
		expect(
			document.querySelector('.unlink-confirmation')?.textContent,
		).toContain('作業履歴は消えません')
		await press('やめる')
		expect(unlinkCalls()).toHaveLength(0)
		expect(document.activeElement).toBe(button('連携を解除する'))
	})

	it('sends one request without choosing a target, signs out and tells the result', async () => {
		let release: (response: Response) => void = () => {}
		const { session, router, unlinkCalls } = await openAccountPage(
			() =>
				new Promise<Response>((resolve) => {
					release = resolve
				}),
		)
		await press('連携を解除する')
		const submit = button('解除する')
		await act(async () => {
			submit?.click()
			submit?.click()
		})
		await flush()
		expect(button('解除しています…')?.disabled).toBe(true)
		expect(unlinkCalls()).toHaveLength(1)
		expect(unlinkCalls()[0]?.[1]).toMatchObject({
			method: 'POST',
			body: undefined,
			headers: { Authorization: 'Bearer synthetic-id' },
		})
		expect(session.signOut).not.toHaveBeenCalled()
		release(removed())
		await flush()
		expect(session.signOut).toHaveBeenCalledTimes(1)
		expect(router.state.location.pathname).toBe('/login')
		expect(document.querySelector('[role="status"]')?.textContent).toContain(
			'連携を解除しました',
		)
	})

	it('keeps the login after a temporary failure and accepts an already removed link on retry', async () => {
		const answers = [
			failure('TEMPORARY_UNAVAILABLE', 503),
			failure('WEB_ACCOUNT_REQUIRED', 409),
		]
		const { session, router } = await openAccountPage(
			() => answers.shift() ?? removed(),
		)
		await press('連携を解除する')
		await press('解除する')
		expect(document.querySelector('[role="alert"]')?.textContent).toContain(
			'もう一度お試しください',
		)
		expect(session.signOut).not.toHaveBeenCalled()
		expect(router.state.location.pathname).toBe('/mypage/account')
		await press('解除する')
		expect(router.state.location.pathname).toBe('/login')
		expect(text()).toContain('連携を解除しました')
	})

	it('renews App Check once', async () => {
		const answers = [failure('APP_CHECK_REQUIRED', 403), removed()]
		const { appCheck, unlinkCalls } = await openAccountPage(
			() => answers.shift() ?? removed(),
		)
		appCheck.mockClear()
		await press('連携を解除する')
		await press('解除する')
		expect(unlinkCalls()).toHaveLength(2)
		expect(appCheck.mock.calls).toEqual([[false], [true]])
		expect(text()).toContain('連携を解除しました')
	})

	it.each([
		['SERVICE_ACCESS_RESTRICTED', 'サービスの利用を制限しています'],
		['DATA_DELETION_IN_PROGRESS', '保存データの削除手続き中です'],
	])('shows %s instead of claiming removal', async (code, heading) => {
		await openAccountPage(() => failure(code, 403))
		await press('連携を解除する')
		await press('解除する')
		expect(document.querySelector('h1')?.textContent).toBe(heading)
		expect(text()).toContain('連携の解除はできません')
		expect(text()).not.toContain('連携を解除しました')
	})

	it('signs out without claiming removal when this login was already replaced', async () => {
		const { router } = await openAccountPage(() =>
			failure('AUTH_REQUIRED', 401),
		)
		await press('連携を解除する')
		await press('解除する')
		expect(router.state.location.pathname).toBe('/login')
		expect(text()).toContain('ログイン状態が解除されました')
		expect(text()).not.toContain('連携を解除しました')
	})

	it('does not sign out a different person who logged in while waiting', async () => {
		let release: (response: Response) => void = () => {}
		const { session, setUID } = await openAccountPage(
			() =>
				new Promise<Response>((resolve) => {
					release = resolve
				}),
		)
		await press('連携を解除する')
		await press('解除する')
		await act(async () => setUID('another'))
		release(removed())
		await flush()
		expect(session.signOut).not.toHaveBeenCalled()
		expect(session.currentUID()).toBe('another')
	})

	it('reports removal even if an earlier read is rejected after it', async () => {
		let releasePage: (response: Response) => void = () => {}
		const { session, runtime, router } = await openAccountPage(
			async () => {
				// 先に始めた取得の拒否が、解除の応答より先に届く。
				releasePage(failure('WEB_ACCOUNT_REQUIRED', 409))
				for (let i = 0; i < 50; i++) await Promise.resolve()
				return removed()
			},
			() =>
				new Promise<Response>((resolve) => {
					releasePage = resolve
				}),
		)
		await act(async () => runtime.memory.setRouteActive(true))
		await flush()
		await press('連携を解除する')
		await press('解除する')
		await flush(60)
		expect(router.state.location.pathname).toBe('/login')
		expect(text()).toContain('連携を解除しました')
		expect(session.signOut).toHaveBeenCalledTimes(1)
	})

	it('does not read the month while waiting, so removal is reported even during a home refresh', async () => {
		let homeReads = 0
		let monthReads = 0
		const { runtime, router } = await openAccountPage(
			async () => {
				await new Promise((resolve) => setTimeout(resolve, 20))
				return removed()
			},
			(path) => {
				if (path === '/api/mypage/month')
					return ++monthReads === 1
						? Response.json(monthFixture)
						: failure('WEB_ACCOUNT_REQUIRED', 409)
				return ++homeReads === 1
					? Response.json(fixture)
					: new Promise<Response>(() => {})
			},
		)
		await act(async () => runtime.memory.setRouteActive(true))
		await act(async () => {
			await vi.waitFor(() =>
				expect(runtime.months?.getSnapshot().data).not.toBeNull(),
			)
		})
		await act(async () => {
			void runtime.memory.refresh()
		})
		expect(runtime.memory.getSnapshot().busy).toBe(true)
		await press('連携を解除する')
		await press('解除する')
		await act(async () => {
			await vi.waitFor(() =>
				expect(router.state.location.pathname).toBe('/login'),
			)
		})
		expect(monthReads).toBe(1)
		expect(text()).toContain('連携を解除しました')
	})

	it('resumes the canceled month read when the link could not be removed', async () => {
		let monthReads = 0
		const { runtime } = await openAccountPage(
			() => failure('TEMPORARY_UNAVAILABLE', 503),
			(path) => {
				if (path !== '/api/mypage/month') return Response.json(fixture)
				monthReads++
				return monthReads === 1
					? new Promise<Response>(() => {})
					: Response.json(monthFixture)
			},
		)
		await act(async () => runtime.memory.setRouteActive(true))
		await flush()
		await press('連携を解除する')
		await press('解除する')
		await act(async () => {
			await vi.waitFor(() =>
				expect(runtime.months?.getSnapshot().busy).toBe(false),
			)
		})
		expect(monthReads).toBe(2)
		expect(runtime.months?.getSnapshot()).toMatchObject({
			busy: false,
			error: null,
			data: { month: monthFixture.month },
		})
	})
})
