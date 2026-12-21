import { readFileSync } from 'node:fs'
import {
	createMemoryHistory,
	createRootRoute,
	createRouter,
	RouterContextProvider,
} from '@tanstack/react-router'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { SiteHeader } from './components/site-header'

// 小さい画面・支援技術での使いやすさに関わる宣言を、CSS と描画結果から確かめる。
const css = readFileSync(
	new URL('./style.css', import.meta.url),
	'utf8',
).replace(/\/\*[\s\S]*?\*\//g, '')

// 同じセレクタを宣言した規則のうち、後に書かれた宣言が効く。
function declarationOf(selector: string, property: string) {
	return [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)]
		.filter(([, selectors]) =>
			// :is(...) の中のカンマは区切りとして扱わない。
			selectors.split(/,(?![^(]*\))/).some((s) => s.trim() === selector),
		)
		.flatMap(([, , body]) =>
			[...body.matchAll(new RegExp(`${property}:\\s*([^;]+);`, 'g'))].map((m) =>
				m[1].trim(),
			),
		)
		.at(-1)
}

describe('small screen and assistive technology styles', () => {
	it('keeps the consent checkboxes from shrinking when the label wraps', () => {
		expect(declarationOf('.consent-label input', 'flex-shrink')).toBe('0')
	})

	it('lets the start and end times wrap instead of overflowing when text is enlarged', () => {
		expect(declarationOf('.time-row', 'flex-wrap')).toBe('wrap')
		// 折り返した後も、終了側の時刻は行の右端にそろえる。
		expect(declarationOf('.time-row > div:last-child', 'margin-left')).toBe(
			'auto',
		)
	})

	it('keeps the skip link at least 44px tall when it appears on focus', () => {
		expect(declarationOf('.skip-link', 'min-height')).toBe('44px')
	})

	it('underlines links inside running text so they are not told apart by color alone', () => {
		const rule = css.match(
			/:where\(main p a[^)]*\):not\(\.button\)\s*\{([^}]*)\}/,
		)
		expect(rule?.[1]).toMatch(/text-decoration:\s*underline/)
	})
})

describe('site header link name', () => {
	it('contains the visible logo text so voice control can call it', () => {
		const router = createRouter({
			routeTree: createRootRoute(),
			history: createMemoryHistory(),
		})
		const html = renderToStaticMarkup(
			<RouterContextProvider router={router}>
				<SiteHeader />
			</RouterContextProvider>,
		)
		const label = html.match(/aria-label="([^"]+)"/)?.[1] ?? ''
		const visible = [
			...html.matchAll(/<p class="brand-(?:name|page)">([^<]+)<\/p>/g),
		]
			.map((m) => m[1])
			.join(' ')
		expect(visible).toBe('オンライン作業部屋 マイページ')
		expect(label).toContain(visible)
	})
})
