// @vitest-environment jsdom
import { createMemoryHistory, RouterProvider } from '@tanstack/react-router'
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp } from './app'
import { BrowserRuntime } from './runtime'
import { renderStaticHome } from './static-pages'

;(globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true

const liveURL = 'https://www.youtube.com/channel/UChBj4xZePvWyGmTKct5FBcg/live'

beforeEach(() =>
	vi.stubEnv('VITE_FIREBASE_PROJECT_ID', 'test-youtube-study-space'),
)
afterEach(() => {
	vi.unstubAllEnvs()
	document.body.replaceChildren()
})

function hrefs(root: ParentNode) {
	return [...root.querySelectorAll('a')].map((a) => a.getAttribute('href'))
}

describe('static top page', () => {
	it('explains the service, the YouTube data purpose and links to the policies without JavaScript', () => {
		const html = renderStaticHome()
		const page = document.createElement('div')
		page.innerHTML = html
		const text = page.textContent ?? ''
		expect(text).toContain('オンライン作業部屋')
		expect(page.querySelector('h1')?.textContent).toBe(
			'自分のペースで、少しずつ。',
		)
		expect(text).toContain('いっしょに作業する場所です')
		expect(text).toContain(
			'YouTube Data APIの読み取り専用権限への同意をお願いしています',
		)
		expect(text).toContain('ご自身のYouTubeチャンネルを確認するために使います')
		expect(text).toContain(
			'投稿したり、編集したり、削除したりすることはありません',
		)
		const main = page.querySelector('main')
		expect(main && hrefs(main)).toEqual(
			expect.arrayContaining(['/privacy', '/terms', '/login', liveURL]),
		)
		const footer = page.querySelector('footer')
		expect(footer && hrefs(footer)).toEqual(
			expect.arrayContaining(['/privacy', '/terms', '/contact']),
		)
		expect(html).not.toContain('<script')
		// 審査のための隠しテキストは置かない。利用者に見える内容をそのまま静的にしている。
		expect(html).not.toMatch(/\shidden[\s>=]|style=|display:\s*none/)
	})

	it('is the same markup the app renders at / so the swap on start-up changes nothing visible', async () => {
		const runtime = new BrowserRuntime(
			null,
			{ privacy: 'synthetic-v1', terms: 'synthetic-v1' },
			vi.fn<typeof fetch>(),
			'LOGIN_UNAVAILABLE',
		)
		const router = createApp(
			runtime,
			createMemoryHistory({ initialEntries: ['/'] }),
		)
		const container = document.createElement('div')
		document.body.append(container)
		const root = createRoot(container)
		await act(async () => {
			root.render(<RouterProvider router={router} />)
		})
		for (let i = 0; i < 12; i++)
			await act(async () => {
				await Promise.resolve()
			})
		expect(router.state.location.pathname).toBe('/')
		expect(container.innerHTML).toBe(renderStaticHome())
		await act(async () => root.unmount())
		runtime.memory.dispose()
	})

	it('omits the live link outside the reviewed projects, as the app does', () => {
		vi.stubEnv('VITE_FIREBASE_PROJECT_ID', 'unknown-project')
		expect(renderStaticHome()).not.toContain('/live')
	})
})
