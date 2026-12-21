// @vitest-environment jsdom
import { createMemoryHistory, RouterProvider } from '@tanstack/react-router'
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp } from './app'
import { BrowserRuntime } from './runtime'
import { removeStaticHome } from './static-home-marker'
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
			'ご自身のYouTubeチャンネルを確認するため、読み取りだけの許可をお願いしています',
		)
		// 用途の説明はボタンの下。スマホで最初のボタンを押し下げない。
		expect(text.indexOf('マイページへ')).toBeLessThan(
			text.indexOf('読み取りだけの許可'),
		)
		const main = page.querySelector('main')
		expect(main && hrefs(main)).toEqual(
			expect.arrayContaining(['/login', liveURL]),
		)
		// プライバシーポリシーと利用規約へのリンクは、JavaScriptなしでも使える共有フッターに置く。
		// 本文の英語の要約にも /privacy へのリンクを置くが、リンクの文言がフッターと違うので、
		// 静的トップを取り除くときのフォーカスの移し先は曖昧にならない。
		const footer = page.querySelector('footer')
		expect(footer && hrefs(footer)).toEqual(
			expect.arrayContaining(['/privacy', '/terms', '/contact']),
		)
		expect(hrefs(page).filter((href) => href === '/privacy')).toHaveLength(2)
		// 審査で名前が一致する必要があるアプリ名。
		expect(page.querySelector('.eyebrow')?.textContent).toBe(
			'オンライン作業部屋 (Online Study Space)',
		)
		expect(html).not.toContain('<script')
		// 審査のための隠しテキストは置かない。利用者に見える内容をそのまま静的にしている。
		expect(html).not.toMatch(/\shidden[\s>=]|style=|display:\s*none/)
	})

	it('summarises the purpose, the Limited Use commitment and the privacy policy in English for reviewers without JavaScript', () => {
		const page = document.createElement('div')
		page.innerHTML = renderStaticHome()
		const english = page.querySelector<HTMLElement>('main [lang="en"]')
		expect(english).not.toBeNull()
		const text = english?.textContent ?? ''
		expect(text).toContain(
			'account page for viewers of the "Online Study Space" YouTube livestream',
		)
		expect(text).toContain('read-only YouTube scope (youtube.readonly)')
		// 使う場面は、ログインとサポート依頼の本人確認の2つ。投稿などをしないという宣言は、この権限に限る。
		expect(text).toContain(
			'to confirm which YouTube channel is yours when you sign in',
		)
		expect(text).toContain(
			'when you verify your identity for a support request',
		)
		expect(text).toContain(
			'This permission is read-only: it is never used to post, edit or delete anything on your YouTube account.',
		)
		expect(text).not.toContain('only at sign-in')
		// Googleの審査が見る文。リンクを含めても一字一句つながっていること。
		expect(text).toContain(
			"Online Study Space's use of information received from Google APIs will adhere to Google API Services User Data Policy, including the Limited Use requirements.",
		)
		expect(english && hrefs(english)).toEqual([
			'https://developers.google.com/terms/api-services-user-data-policy',
			'/privacy',
		])
		// 日本語の本文とボタンの下に置く（スマホで最初のボタンを押し下げない）。
		expect(
			page.textContent?.indexOf('This is the account page'),
		).toBeGreaterThan((page.textContent ?? '').indexOf('読み取りだけの許可'))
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
		// 静的HTMLと違ってよいのは、Cookie設定ボタンの無効化（JavaScriptなしでは開けない）だけ。
		const staticHome = renderStaticHome()
		expect(staticHome.match(/ disabled=""/g)).toHaveLength(1)
		expect(staticHome).toContain(
			'<button type="button" disabled="">Cookie設定</button>',
		)
		// 静的HTMLの文字参照（&#x27; など）はブラウザーの解析で正規化されるので、同じ解析を通して比べる。
		const parsed = document.createElement('div')
		parsed.innerHTML = staticHome.replace(' disabled=""', '')
		expect(container.innerHTML).toBe(parsed.innerHTML)
		await act(async () => root.unmount())
		runtime.memory.dispose()
	})

	it('omits the live link outside the reviewed projects, as the app does', () => {
		vi.stubEnv('VITE_FIREBASE_PROJECT_ID', 'unknown-project')
		expect(renderStaticHome()).not.toContain('/live')
	})
})

describe('handing over from the static top page', () => {
	function pages() {
		document.body.innerHTML = `
			<div id="static-home"><a href="/login">マイページへ</a><a href="/privacy">プライバシー</a><button type="button" disabled>Cookie設定</button></div>
			<div id="root"><a href="/login">マイページへ</a><aside><button type="button">許可する</button></aside><a href="/privacy">プライバシー</a><button type="button">Cookie設定</button></div>`
		return {
			staticHome: document.getElementById('static-home') as HTMLElement,
			app: document.getElementById('root') as HTMLElement,
		}
	}
	it('moves focus to the same link in the app before removing the static page', () => {
		const { staticHome, app } = pages()
		staticHome.querySelectorAll('a')[1]?.focus()
		removeStaticHome(staticHome, app)
		expect(document.getElementById('static-home')).toBeNull()
		expect(document.activeElement).toBe(app.querySelector('a[href="/privacy"]'))
	})
	it.each(['Privacy Policy', 'プライバシー'])(
		'moves focus from the "%s" link of the real static top page to the link with the same wording in the app',
		(label) => {
			const html = renderStaticHome()
			document.body.innerHTML = `<div id="static-home">${html}</div><div id="root">${html.replace(' disabled=""', '')}</div>`
			const staticHome = document.getElementById('static-home') as HTMLElement
			const app = document.getElementById('root') as HTMLElement
			const privacyLinks = (root: HTMLElement) =>
				[...root.querySelectorAll('a[href="/privacy"]')] as HTMLElement[]
			const link = privacyLinks(staticHome).find((a) => a.textContent === label)
			link?.focus()
			removeStaticHome(staticHome, app)
			expect(document.activeElement).toBe(
				privacyLinks(app).find((a) => a.textContent === label),
			)
		},
	)
	it('leaves focus alone when nothing in the static page has it', () => {
		const { staticHome, app } = pages()
		const outside = app.querySelector('button') as HTMLElement
		outside.focus()
		removeStaticHome(staticHome, app)
		expect(document.getElementById('static-home')).toBeNull()
		expect(document.activeElement).toBe(outside)
	})
})
