// @vitest-environment jsdom
import {
	createMemoryHistory,
	createRootRoute,
	createRouter,
	RouterContextProvider,
} from '@tanstack/react-router'
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import fixture from '../../../../docs/mypage/fixtures/available.json'
import type { MyPage } from './contract'
import { type MemoryState, MyPageMemory, mergeResponse } from './memory'
import { MyPageView } from './view'

if (typeof HTMLDialogElement.prototype.showModal !== 'function') {
	HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
		this.open = true
	}
}

let root: Root | null = null
let container: HTMLElement | null = null
afterEach(() => {
	act(() => root?.unmount())
	container?.remove()
	root = null
	container = null
	vi.useRealTimers()
	vi.restoreAllMocks()
})

function loaded(error: string | null = null): MemoryState {
	return {
		phase: 'authenticated',
		data: mergeResponse(null, structuredClone(fixture) as MyPage),
		busy: false,
		error,
		held: error !== null,
		receivedAt: null,
	}
}
function show(
	state: MemoryState,
	retryWait?: () => number,
	refresh: () => void = () => {},
) {
	const router = createRouter({
		routeTree: createRootRoute(),
		history: createMemoryHistory(),
	})
	container = document.createElement('div')
	document.body.appendChild(container)
	root = createRoot(container)
	const update = (next: MemoryState) =>
		act(() => {
			root?.render(
				<RouterContextProvider router={router}>
					<MyPageView
						state={next}
						refresh={refresh}
						logout={() => {}}
						cookieSettings={() => {}}
						liveURL={null}
						retryWait={retryWait}
					/>
				</RouterContextProvider>,
			)
		})
	update(state)
	return update
}
const refreshButton = () =>
	document.querySelector<HTMLButtonElement>('.refresh-button')

describe('refresh for keyboard and screen reader users', () => {
	const note = () =>
		document.querySelector('header [role="status"]')?.textContent

	// 押した更新が受け付けられたかどうかまで含めて確かめるため、本物のMyPageMemoryにつなぐ。
	async function connected() {
		let now = Date.parse('2026-10-06T03:00:00Z')
		let settle: { ok: () => void; fail: () => void } | null = null
		const load = vi.fn(
			() =>
				new Promise<MyPage>((resolve, reject) => {
					settle = {
						ok: () => resolve(structuredClone(fixture) as MyPage),
						fail: () => reject(new Error('synthetic')),
					}
				}),
		)
		const memory = new MyPageMemory(
			load,
			async () => {},
			() => now,
		)
		const finish = (result: 'ok' | 'fail') =>
			act(async () => settle?.[result]())
		memory.setIdentity('synthetic')
		await finish('ok')
		const update = show(memory.getSnapshot(), undefined, () => {
			void memory.refresh(true)
		})
		const unsubscribe = memory.subscribe(() => update(memory.getSnapshot()))
		return {
			load,
			finish,
			wait: (ms: number) => {
				now += ms
			},
			periodic: () => act(async () => void memory.refresh(false, true)),
			dispose: () => {
				unsubscribe()
				memory.dispose()
			},
		}
	}
	const press = () => act(async () => refreshButton()?.click())

	it('keeps focus, ignores presses while running and announces the result', async () => {
		const t = await connected()
		const button = refreshButton()
		button?.focus()
		await press()
		expect(t.load).toHaveBeenCalledTimes(2)
		expect(document.activeElement).toBe(button)
		expect(button?.getAttribute('aria-disabled')).toBe('true')
		expect(note()).toBe('更新しています…')
		t.wait(3_000)
		await press()
		await t.finish('ok')
		expect(t.load).toHaveBeenCalledTimes(2)
		expect(document.activeElement).toBe(button)
		expect(note()).toBe('更新しました。')
		t.dispose()
	})

	it('stays silent for a periodic refresh, even after a press that was not accepted', async () => {
		const t = await connected()
		await press()
		await t.finish('ok')
		await press()
		expect(t.load).toHaveBeenCalledTimes(2)
		t.wait(5 * 60_000)
		await t.periodic()
		expect(t.load).toHaveBeenCalledTimes(3)
		expect(note()).toBe('')
		await t.finish('ok')
		expect(note()).toBe('')
		t.dispose()
	})

	it('never reports success after a failure', async () => {
		const t = await connected()
		await press()
		await t.finish('fail')
		expect(note()).toBe('')
		expect(document.querySelector('main .notice')?.textContent).toContain(
			'最新の情報に更新できませんでした。',
		)
		t.dispose()
	})
})

describe('refresh while it cannot run', () => {
	it('offers a reload instead of an endless loading state when no fetch starts', () => {
		show({ ...loaded(), data: null })
		expect(document.body.textContent).toContain('情報を取得できませんでした')
		expect(document.body.textContent).not.toContain('読み込んでいます…')
		expect(
			[...document.querySelectorAll('button')].some(
				(item) => item.textContent === '再読み込み' && !item.disabled,
			),
		).toBe(true)
	})

	it('explains being offline and re-enables refresh when the connection returns', () => {
		const online = vi.spyOn(navigator, 'onLine', 'get')
		online.mockReturnValue(false)
		show(loaded())
		expect(document.body.textContent).toContain(
			'オフラインです。通信が戻ると自動で更新します。',
		)
		expect(refreshButton()?.disabled).toBe(true)
		online.mockReturnValue(true)
		act(() => {
			window.dispatchEvent(new Event('online'))
		})
		expect(document.body.textContent).not.toContain('オフラインです')
		expect(refreshButton()?.disabled).toBe(false)
	})

	it('explains the rate-limit wait on every refresh control and lifts it when the wait ends', () => {
		vi.useFakeTimers()
		const until = Date.now() + 60_000
		show(loaded('RATE_LIMITED'), () => until - Date.now())
		expect(document.body.textContent).toContain(
			'いまは更新できません。少し待ってからお試しください。',
		)
		expect(refreshButton()?.disabled).toBe(true)
		const retry = [...document.querySelectorAll('button')].find(
			(item) => item.textContent === '再試行',
		)
		expect(retry?.disabled).toBe(true)
		act(() => {
			vi.advanceTimersByTime(60_100)
		})
		expect(document.body.textContent).not.toContain('いまは更新できません')
		expect(refreshButton()?.disabled).toBe(false)
	})

	it('re-reads the remaining wait when the timer fires, so a changed device clock cannot keep refresh disabled', () => {
		vi.useFakeTimers()
		// 待機の残りは外から与える。最初は60秒、タイマーの発火時にはまだ30秒残っている想定。
		let rest = 60_000
		show(loaded('RATE_LIMITED'), () => rest)
		expect(refreshButton()?.disabled).toBe(true)
		rest = 30_000
		act(() => {
			vi.advanceTimersByTime(60_100)
		})
		expect(refreshButton()?.disabled).toBe(true)
		rest = 0
		act(() => {
			vi.advanceTimersByTime(30_100)
		})
		expect(refreshButton()?.disabled).toBe(false)
	})

	it('stops calling retained values today or this week while offline', () => {
		vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
		show(loaded())
		const text = document.body.textContent ?? ''
		expect(text).toContain('10/6の作業時間')
		expect(text).toContain('10/5（月）からの週')
		expect(text).not.toContain('・今日')
		expect(text).not.toContain('今週')
	})

	it('shows the reason instead of an enabled reload button after a failed first load', () => {
		vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
		show({ ...loaded('TEMPORARY_UNAVAILABLE'), data: null })
		const reload = [...document.querySelectorAll('button')].find(
			(item) => item.textContent === '再読み込み',
		)
		expect(reload?.disabled).toBe(true)
		expect(document.body.textContent).toContain('オフラインです')
	})
})

describe('account panel while the first load is running', () => {
	it('says it is loading instead of reporting a failure', () => {
		show({ ...loaded(), data: null, busy: true })
		act(() => {
			document.querySelector<HTMLButtonElement>('.avatar-button')?.click()
		})
		const dialog = document.querySelector('dialog')
		expect(dialog?.textContent).toContain('読み込み中…')
		expect(dialog?.textContent).not.toContain('取得できませんでした')
	})

	it('tells a hidden channel apart from a short wait when the channel details are too old', () => {
		const state = loaded()
		if (!state.data) throw new Error('synthetic data missing')
		state.data.account = {
			data: null,
			asOf: null,
			stale: true,
			reason: 'METADATA_TOO_OLD',
		}
		show(state)
		act(() => {
			document.querySelector<HTMLButtonElement>('.avatar-button')?.click()
		})
		const text = document.querySelector('dialog')?.textContent
		expect(text).toContain('チャンネル名やアイコンを表示できません。')
		expect(text).toContain(
			'この画面を閉じて、少し待ってから右上の「更新」を押してください',
		)
		expect(text).toContain('チャンネルが非公開の場合は表示されません')
	})
})
