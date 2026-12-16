// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { focusRouteStart } from './route-focus'

afterEach(() => {
	document.body.innerHTML = ''
	vi.useRealTimers()
})

async function settle() {
	await Promise.resolve()
	await new Promise((resolve) => setTimeout(resolve, 0))
}

function showPage(html: string) {
	document.body.innerHTML = html
}

describe('focusRouteStart', () => {
	it('focuses the first heading of the page', () => {
		showPage('<main><h1>本文</h1><p>説明</p></main>')
		const stop = focusRouteStart()
		expect(document.activeElement?.textContent).toBe('本文')
		stop()
	})

	it('falls back to the main landmark when the page has no heading yet', () => {
		showPage('<main><p>確認しています</p></main>')
		const stop = focusRouteStart()
		expect(document.activeElement?.tagName).toBe('MAIN')
		stop()
	})

	it('moves focus to the heading of the page that replaces a pending one', async () => {
		showPage('<main><h1>確認しています</h1></main>')
		const stop = focusRouteStart()
		showPage('<main><h1>ログイン</h1></main>')
		await settle()
		expect(document.activeElement?.textContent).toBe('ログイン')
		stop()
	})

	it('does not take focus back from a control the user has moved to', async () => {
		showPage('<main><h1>確認しています</h1></main>')
		const stop = focusRouteStart()
		showPage('<main><h1>ログイン</h1><button>送信</button></main>')
		document.querySelector('button')?.focus()
		await settle()
		showPage('<main><h1>別の画面</h1></main>')
		await settle()
		expect(document.activeElement).toBe(document.body)
		stop()
	})

	it('moves from the main landmark to the heading that appears inside it', async () => {
		showPage('<main><p>確認しています</p></main>')
		const stop = focusRouteStart()
		expect(document.activeElement?.tagName).toBe('MAIN')
		document
			.querySelector('main')
			?.insertAdjacentHTML('afterbegin', '<h1>ログイン</h1>')
		await settle()
		expect(document.activeElement?.textContent).toBe('ログイン')
		stop()
	})

	it('stops following the page when focus moves elsewhere without a key or tap', async () => {
		showPage('<main><h1>確認しています</h1></main><button>別</button>')
		const stop = focusRouteStart()
		document.querySelector('button')?.focus()
		showPage('<main><h1>ログイン</h1></main>')
		await settle()
		expect(document.activeElement).toBe(document.body)
		stop()
	})

	it('stops following the page once the user starts typing', async () => {
		showPage('<main><h1>確認しています</h1></main>')
		const stop = focusRouteStart()
		document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab' }))
		showPage('<main><h1>ログイン</h1></main>')
		await settle()
		expect(document.activeElement).toBe(document.body)
		stop()
	})

	it('stops following the page after the settling period', async () => {
		vi.useFakeTimers()
		showPage('<main><h1>確認しています</h1></main>')
		focusRouteStart()
		vi.advanceTimersByTime(10_000)
		showPage('<main><h1>ログイン</h1></main>')
		await vi.advanceTimersByTimeAsync(0)
		expect(document.activeElement).toBe(document.body)
	})
})
