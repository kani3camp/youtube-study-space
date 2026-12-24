import { mkdtempSync, readdirSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { build, preview } from 'vite'
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest'
import { previewRewrite } from '../scripts/static-pages.ts'
import { PAST_MONTH_NOTICE } from './features/mypage/month/plan-copy.ts'
import { hostingCandidate, validateHostingAssets } from './hosting.ts'

const root = resolve(import.meta.dirname, '..')
const emptyRoot = '<div id="root"></div>'
let out = ''
const read = (name: string) => readFileSync(join(out, name), 'utf8')

function listing(directory = out, prefix = ''): string[] {
	return readdirSync(directory, { withFileTypes: true }).flatMap((entry) =>
		entry.isDirectory()
			? listing(join(directory, entry.name), `${prefix}${entry.name}/`)
			: [`${prefix}${entry.name}`],
	)
}

beforeAll(async () => {
	out = mkdtempSync(join(tmpdir(), 'mypage-static-pages-'))
	await build({
		root,
		logLevel: 'silent',
		build: { outDir: out, emptyOutDir: true },
	})
}, 120_000)
afterAll(() => rmSync(out, { recursive: true, force: true }))

describe('month feature switch', () => {
	// 公開設定がないビルドはログイン後のコードを丸ごと落とすため、合成の値を入れて、切替の設定だけの差を見る。
	const configured = {
		VITE_FIREBASE_API_KEY: 'synthetic-key',
		VITE_FIREBASE_AUTH_DOMAIN: 'synthetic.example.invalid',
		VITE_FIREBASE_PROJECT_ID: 'demo-synthetic',
		VITE_FIREBASE_APP_ID: '1:123456789:web:synthetic',
		VITE_APP_CHECK_SITE_KEY: 'synthetic-site-key',
	}
	async function scripts(monthlyHistory: string) {
		for (const [name, value] of Object.entries(configured))
			vi.stubEnv(name, value)
		vi.stubEnv('VITE_MYPAGE_MONTHLY_HISTORY', monthlyHistory)
		const directory = mkdtempSync(join(tmpdir(), 'mypage-months-'))
		try {
			await build({
				root,
				logLevel: 'silent',
				build: { outDir: directory, emptyOutDir: true },
			})
			return listing(directory)
				.filter((name) => name.endsWith('.js'))
				.map((name) => readFileSync(join(directory, name), 'utf8'))
				.join('')
		} finally {
			vi.unstubAllEnvs()
			rmSync(directory, { recursive: true, force: true })
		}
	}
	const parts = [
		'/api/mypage/month',
		'月のふり返り',
		'作業名ごとの時間',
		PAST_MONTH_NOTICE.title,
		PAST_MONTH_NOTICE.body,
	]

	it('ships month requests, headings and the draft notice only when enabled', async () => {
		const enabled = await scripts('true')
		for (const part of parts) expect(enabled).toContain(part)
		for (const value of ['', 'false', '1']) {
			const disabled = await scripts(value)
			expect(disabled).toContain('synthetic-site-key')
			for (const part of parts) expect(disabled).not.toContain(part)
		}
	}, 120_000)
})

describe('built HTML files', () => {
	it('serves the readable top page at / and keeps every other route on an empty app shell', () => {
		const home = read('index.html')
		const shell = read('app.html')
		for (const required of [
			'<h1>自分のペースで、少しずつ。</h1>',
			'読み取りだけの許可をお願いしています',
			'href="/privacy"',
			'href="/terms"',
			'<p class="eyebrow">オンライン作業部屋 (Online Study Space)</p>',
			'<title>オンライン作業部屋 (Online Study Space)</title>',
		])
			expect(home).toContain(required)
		// 静的トップは#rootの外に置く。アプリが描画するまで#rootは空のまま。
		expect(home).toContain(`<div id="static-home"><div class="app-shell`)
		expect(home).toContain(`</div>${emptyRoot}`)

		// ログイン・callback・マイページなど「/」以外の経路のフォールバック。
		// トップの本文が、アプリの描画前にも一瞬たりとも出てはならない。
		expect(shell).toContain(emptyRoot)
		for (const forbidden of [
			'自分のペースで、少しずつ。',
			'読み取りだけの許可',
			'class="site-header"',
			'class="site-footer',
			'href="/privacy"',
			'static-home',
			'Online Study Space',
		])
			expect(shell).not.toContain(forbidden)
		// ほかの経路のタイトルは変えない。
		expect(shell).toContain('<title>オンライン作業部屋 マイページ</title>')
	})

	it('loads the same script and style in the top page and in the app shell', () => {
		const assets = (html: string) =>
			[...html.matchAll(/(?:src|href)="(\/assets\/[^"]+)"/g)].map((m) => m[1])
		expect(assets(read('index.html')).sort()).toEqual(
			assets(read('app.html')).sort(),
		)
		expect(assets(read('app.html'))).toHaveLength(2)
	})

	it('adds no inline script, so the Content-Security-Policy stays strict', () => {
		for (const file of ['index.html', 'app.html', 'privacy.html', 'terms.html'])
			expect(read(file)).not.toMatch(/<script(?![^>]*\ssrc=)[^>]*>/)
	})

	it('keeps the policy pages and gives the Hosting fallback an existing file', () => {
		expect(read('privacy.html')).toContain('プライバシーポリシー')
		expect(read('terms.html')).toContain('利用規約')
		const paths = listing()
		validateHostingAssets(paths)
		const rewrites = hostingCandidate(
			{
				environment: 'development',
				projectID: 'synthetic-project',
				publicOrigin: 'https://synthetic.example.invalid',
				serviceID: 'synthetic-service',
				region: 'asia-southeast2',
				target: 'synthetic',
				inventory: {
					reviewed: true,
					script: ['https://scripts.example.invalid'],
					connect: ['https://connect.example.invalid'],
					frame: ['https://frames.example.invalid'],
					image: [
						'https://images.example.invalid',
						'https://yt3.ggpht.com',
						'https://yt3.googleusercontent.com',
					],
					analyticsApproved: false,
				},
			},
			paths,
		).firebase.hosting.rewrites
		const fallback = rewrites.find((rule) => rule.source === '**')
		expect(fallback?.destination).toBe('/app.html')
		expect(paths).toContain('app.html')
	})
})

describe('vite preview routing', () => {
	const files = new Set([
		'/index.html',
		'/app.html',
		'/privacy.html',
		'/favicon.png',
		'/assets/index-12345678.js',
	])
	it.each([
		['/', '/'],
		['/?utm=1', '/?utm=1'],
		['/index.html', '/index.html'],
		['/privacy', '/privacy.html'],
		['/terms/', '/terms.html'],
		['/assets/index-12345678.js', '/assets/index-12345678.js'],
		['/favicon.png', '/favicon.png'],
		['/login', '/app.html'],
		['/login?error=x&a=b?c', '/app.html?error=x&a=b?c'],
		['/login/channel-confirm', '/app.html'],
		['/mypage', '/app.html'],
		['/mypage/account', '/app.html'],
		['/privacy_policy', '/app.html'],
		['/unknown', '/app.html'],
		['/unknown.txt', '/app.html'],
		['/unknown.html', '/app.html'],
		['/missing.js', '/app.html'],
		['/assets/missing-12345678.js', '/app.html'],
	])('maps %s to %s', (url, expected) => {
		expect(previewRewrite(url, (pathname) => files.has(pathname))).toBe(
			expected,
		)
	})

	it('serves only the built files and the app shell from a running preview server', async () => {
		const server = await preview({
			root,
			logLevel: 'silent',
			build: { outDir: out },
			preview: { port: 0, host: '127.0.0.1' },
		})
		try {
			const origin = server.resolvedUrls?.local[0]?.replace(/\/$/, '')
			const body = async (path: string) =>
				(await fetch(`${origin}${path}`)).text()
			expect(await body('/')).toContain('自分のペースで、少しずつ。')
			for (const path of [
				'/login',
				'/mypage?code=synthetic&state=synthetic',
				'/unknown.txt',
				'/unknown.html',
				'/missing.js',
				'/../package.json',
			])
				expect(await body(path), path).not.toContain('自分のペースで')
			expect(await body('/app.html')).toContain(emptyRoot)
			expect(await body('/privacy')).toContain('プライバシーポリシー')
		} finally {
			await server.close()
		}
	})
})
