import { readFileSync } from 'node:fs'
import {
	createMemoryHistory,
	createRootRoute,
	createRouter,
	RouterContextProvider,
} from '@tanstack/react-router'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { PrivacyPolicy, TermsOfUse } from './policies'

// Tailwind の preflight は ul/ol の記号と番号、見出しの大きさを消す。
// ポリシー2ページの本文でだけそれを戻し、ほかの画面の見た目には触れないことを確かめる。
const css = readFileSync(
	new URL('./style.css', import.meta.url),
	'utf8',
).replace(/\/\*[\s\S]*?\*\//g, '')

function rules() {
	return [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map(
		([, selectors, body]) => ({
			selectors: selectors.split(',').map((s) => s.trim()),
			body,
		}),
	)
}

// 同じセレクタを宣言した規則のうち、後に書かれた宣言が効く。
function declarationOf(selector: string, property: string) {
	return rules()
		.filter(({ selectors }) => selectors.includes(selector))
		.flatMap(({ body }) =>
			[...body.matchAll(new RegExp(`${property}:\\s*([^;]+);`, 'g'))].map((m) =>
				m[1].trim(),
			),
		)
		.at(-1)
}

function render(children: React.ReactNode) {
	const router = createRouter({
		routeTree: createRootRoute(),
		history: createMemoryHistory(),
	})
	return renderToStaticMarkup(
		<RouterContextProvider router={router}>{children}</RouterContextProvider>,
	)
}

describe('policy page list and heading styles', () => {
	it('restores bullets for ul and numbers for ol inside the policy page', () => {
		expect(declarationOf('.policy-page ul', 'list-style')).toBe('disc')
		expect(declarationOf('.policy-page ol', 'list-style')).toBe('decimal')
		expect(declarationOf('.policy-page ul', 'padding-left')).toBeDefined()
		expect(declarationOf('.policy-page ol', 'padding-left')).toBeDefined()
	})

	it('makes h3 sub-headings visibly stronger than body text inside the policy page', () => {
		expect(declarationOf('.policy-page h3', 'font-weight')).toBe('800')
		expect(declarationOf('.policy-page h3', 'border-left')).toBeDefined()
	})

	it('does not restyle list or heading elements outside the policy page', () => {
		const bare = rules()
			.flatMap(({ selectors }) => selectors)
			.filter((selector) => /^(ul|ol|li|h3)\b/.test(selector))
		expect(bare).toEqual([])
	})

	it.each([
		['privacy policy', <PrivacyPolicy key="p" />],
		['terms of use', <TermsOfUse key="t" />],
	])(
		'renders the lists of the %s inside the styled policy page',
		(_, policy) => {
			const html = render(policy)
			const article = html.match(
				/<article class="card policy-page">([\s\S]*)<\/article>/,
			)?.[1]
			expect(article).toMatch(/<(ul|ol)>/)
		},
	)

	it('keeps the privacy policy sub-headings as h3 under the styled policy page', () => {
		const article = render(<PrivacyPolicy />).match(
			/<article class="card policy-page">([\s\S]*)<\/article>/,
		)?.[1]
		expect(article).toContain('<h3>')
	})
})
