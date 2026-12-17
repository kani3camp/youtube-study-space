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
import { type MemoryState, mergeResponse } from './memory'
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
		receivedAt: null,
	}
}
function show(state: MemoryState, retryUntil?: () => number) {
	const router = createRouter({
		routeTree: createRootRoute(),
		history: createMemoryHistory(),
	})
	container = document.createElement('div')
	document.body.appendChild(container)
	root = createRoot(container)
	act(() => {
		root?.render(
			<RouterContextProvider router={router}>
				<MyPageView
					state={state}
					refresh={() => {}}
					logout={() => {}}
					cookieSettings={() => {}}
					liveURL={null}
					retryUntil={retryUntil}
				/>
			</RouterContextProvider>,
		)
	})
}
const refreshButton = () =>
	document.querySelector<HTMLButtonElement>('.refresh-button')

describe('refresh while it cannot run', () => {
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
		show(loaded('RATE_LIMITED'), () => until)
		expect(document.body.textContent).toContain(
			'更新が集中しています。少し待ってからお試しください。',
		)
		expect(refreshButton()?.disabled).toBe(true)
		const retry = [...document.querySelectorAll('button')].find(
			(item) => item.textContent === '再試行',
		)
		expect(retry?.disabled).toBe(true)
		act(() => {
			vi.advanceTimersByTime(60_100)
		})
		expect(document.body.textContent).not.toContain('更新が集中しています')
		expect(refreshButton()?.disabled).toBe(false)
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
		expect(text).toContain('「更新」を押してください')
		expect(text).toContain('チャンネルが非公開の場合は表示されません')
	})
})
