// @vitest-environment jsdom
import { createMemoryHistory, RouterProvider } from '@tanstack/react-router'
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createApp } from './app'
import { withCrashPage } from './crash-page'
import { BrowserRuntime } from './runtime'

const broken = vi.hoisted(() => ({ home: false, header: false }))
vi.mock('./home', () => ({
	PublicHome: () => {
		if (broken.home) throw new Error('synthetic-secret')
		return <main>synthetic home</main>
	},
}))
vi.mock('./components/site-header', async (original) => ({
	...(await original<typeof import('./components/site-header')>()),
	SiteHeader: () => {
		if (broken.header) throw new Error('synthetic-secret')
		return null
	},
}))
;(globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true
window.scrollTo = () => {}

let root: Root
let runtime: BrowserRuntime
beforeEach(() => {
	document.body.innerHTML = '<div id="root"></div>'
	root = createRoot(document.getElementById('root') as HTMLElement)
	// 描画の失敗はReactとルーターがコンソールへ出す。テストの出力には残さない。
	vi.spyOn(console, 'error').mockImplementation(() => {})
	vi.spyOn(console, 'warn').mockImplementation(() => {})
})
afterEach(() => {
	act(() => root.unmount())
	runtime.memory.dispose()
	Object.assign(broken, { home: false, header: false })
	vi.restoreAllMocks()
})

async function open() {
	runtime = new BrowserRuntime(null, { privacy: 'p1', terms: 't1' }, async () =>
		Response.json({ maintenanceEnabled: false }),
	)
	const router = withCrashPage(
		createApp(runtime, createMemoryHistory({ initialEntries: ['/'] })),
	)
	await act(async () => root.render(<RouterProvider router={router} />))
}

it.each(['home', 'header'] as const)(
	'explains in Japanese how to recover when the %s fails to render',
	async (part) => {
		broken[part] = true
		await open()
		expect(document.querySelector('h1')?.textContent).toBe(
			'画面を表示できませんでした',
		)
		expect(document.querySelector('main button')?.textContent).toBe(
			'再読み込み',
		)
		expect(document.querySelector('main a[href="/contact"]')).toBeTruthy()
		expect(document.body.textContent).not.toContain('Something went wrong')
		expect(document.body.textContent).not.toContain('synthetic-secret')
	},
)

it('keeps the normal page when nothing fails', async () => {
	await open()
	expect(document.body.textContent).toContain('synthetic home')
	expect(document.body.textContent).not.toContain('画面を表示できませんでした')
})
