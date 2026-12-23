import { MENU_CATALOG_MAX_BODY_BYTES } from '../lib/menu-catalog'
import {
	createMenuCatalogSource,
	MENU_CATALOG_MIN_FETCH_INTERVAL_MS,
} from './menu-catalog-source'

// このファイルで使う取得先は、架空のドメイン。
const CATALOG_URL = 'https://catalog.example.com/private-path/menu.json'

const item = (overrides: Record<string, unknown> = {}) => ({
	number: 1,
	code: 'sample-tea',
	names: { ja: '見本の紅茶' },
	image: 'https://images.example.com/sample-tea.svg',
	onSale: true,
	...overrides,
})
const catalogBody = (items: unknown[] = [item()]) =>
	JSON.stringify({ schemaVersion: 1, items })

type FetchCall = { url: string; init: RequestInit }

/** 次の応答を順に返す fetch。signal が中断されたら、読み取り中でも失敗する。 */
const fakeFetch = (
	...responders: ((init: RequestInit) => Promise<Response> | Response)[]
) => {
	const calls: FetchCall[] = []
	const impl = vi.fn(
		async (input: RequestInfo | URL, init: RequestInit = {}) => {
			calls.push({ url: String(input), init })
			const responder =
				responders[Math.min(calls.length, responders.length) - 1]
			return responder(init)
		},
	)
	return { impl: impl as unknown as typeof fetch, calls }
}

const abortable = (signal: AbortSignal | null | undefined) =>
	new Promise<never>((_resolve, reject) => {
		signal?.addEventListener('abort', () => {
			reject(new DOMException('aborted', 'AbortError'))
		})
	})

const ok = (body: string | Uint8Array = catalogBody()) =>
	new Response(body as BodyInit, { status: 200 })

const setup = (
	responders: Parameters<typeof fakeFetch>,
	overrides: { url?: string | undefined; timeoutMs?: number } = {},
) => {
	let nowMs = 1_000_000
	const logs: string[] = []
	const { impl, calls } = fakeFetch(...responders)
	const source = createMenuCatalogSource({
		getUrl: () => ('url' in overrides ? overrides.url : CATALOG_URL),
		fetchImpl: impl,
		now: () => nowMs,
		timeoutMs: overrides.timeoutMs ?? 50,
		log: (message) => logs.push(message),
	})
	return {
		source,
		calls,
		logs,
		advance: (ms: number) => {
			nowMs += ms
		},
	}
}

describe('menu catalog source', () => {
	test('reports that it is not configured when the URL is unset or blank, without fetching', async () => {
		for (const url of [undefined, '', '   ']) {
			const { source, calls } = setup([() => ok()], { url })
			expect(await source.get()).toEqual({ configured: false })
			expect(calls).toHaveLength(0)
		}
	})

	test('fetches only the configured URL, with a plain GET that does not follow redirects', async () => {
		const { source, calls } = setup([() => ok()])
		const snapshot = await source.get()
		expect(calls).toHaveLength(1)
		expect(calls[0].url).toBe(CATALOG_URL)
		expect(calls[0].init.method).toBe('GET')
		expect(calls[0].init.redirect).toBe('manual')
		expect(calls[0].init.body).toBeUndefined()
		expect(snapshot.configured && snapshot.catalog?.items).toHaveLength(1)
	})

	test.each([
		['http scheme', 'http://catalog.example.com/menu.json'],
		['no scheme', 'catalog.example.com/menu.json'],
		['file scheme', 'file:///etc/passwd'],
		['no host', 'https:///menu.json'],
		['garbage', 'not a url'],
	])(
		'does not fetch an invalid configured URL (%s) and keeps running',
		async (_label, url) => {
			const { source, calls, logs } = setup([() => ok()], { url })
			expect(await source.get()).toEqual({
				configured: true,
				catalog: undefined,
			})
			expect(calls).toHaveLength(0)
			expect(logs).toHaveLength(1)
			expect(logs[0]).toContain('invalid-url')
			expect(logs[0]).not.toContain(url)
		},
	)

	test('keeps the last accepted catalog when a later fetch fails or is broken, and recovers', async () => {
		const first = catalogBody([item({ code: 'first' })])
		const second = catalogBody([item({ code: 'second' })])
		const { source, advance, logs } = setup([
			() => ok(first),
			() => new Response('boom', { status: 503 }),
			() => ok('{"schemaVersion":1,"items":[]}'),
			() => ok('{not json'),
			() => Promise.reject(new TypeError('fetch failed')),
			() => ok(second),
		])
		const codes = async () => {
			const snapshot = await source.get()
			return snapshot.configured
				? snapshot.catalog?.items.map((i) => i.code)
				: 'unconfigured'
		}
		expect(await codes()).toEqual(['first'])
		for (let attempt = 0; attempt < 4; attempt++) {
			advance(MENU_CATALOG_MIN_FETCH_INTERVAL_MS)
			expect(await codes()).toEqual(['first'])
		}
		advance(MENU_CATALOG_MIN_FETCH_INTERVAL_MS)
		expect(await codes()).toEqual(['second'])
		expect(logs.at(-1)).toContain('取得できるようになりました')
	})

	test('is empty (not an error) before the first catalog could be read, then picks it up', async () => {
		const { source, advance } = setup([
			() => new Response('', { status: 500 }),
			() => ok(),
		])
		expect(await source.get()).toEqual({ configured: true, catalog: undefined })
		advance(MENU_CATALOG_MIN_FETCH_INTERVAL_MS)
		const snapshot = await source.get()
		expect(snapshot.configured && snapshot.catalog?.items[0].code).toBe(
			'sample-tea',
		)
	})

	test('does not fetch again within the minimum interval, even for many callers', async () => {
		const { source, calls, advance } = setup([() => ok(), () => ok()])
		await Promise.all([source.get(), source.get(), source.get()])
		expect(calls).toHaveLength(1)
		advance(MENU_CATALOG_MIN_FETCH_INTERVAL_MS - 1)
		await source.get()
		expect(calls).toHaveLength(1)
		advance(1)
		await source.get()
		expect(calls).toHaveLength(2)
	})

	test('shares a single in-flight fetch between concurrent callers', async () => {
		let release: (() => void) | undefined
		const { source, calls } = setup([
			() =>
				new Promise<Response>((resolve) => {
					release = () => resolve(ok())
				}),
		])
		const pending = [source.get(), source.get()]
		await vi.waitFor(() => expect(release).toBeDefined())
		release?.()
		const snapshots = await Promise.all(pending)
		expect(calls).toHaveLength(1)
		expect(snapshots[0]).toEqual(snapshots[1])
	})

	test.each([301, 302, 307, 308])(
		'rejects a redirect (%i) instead of following it',
		async (status) => {
			const { source, logs } = setup([
				() =>
					new Response(null, {
						status,
						headers: { location: 'https://elsewhere.example.org/menu.json' },
					}),
			])
			expect(await source.get()).toEqual({
				configured: true,
				catalog: undefined,
			})
			expect(logs[0]).toContain('status')
			expect(logs[0]).not.toContain('elsewhere')
		},
	)

	test('gives up on a response that never arrives within the time limit', async () => {
		const { source, logs } = setup([(init) => abortable(init.signal)], {
			timeoutMs: 20,
		})
		expect(await source.get()).toEqual({ configured: true, catalog: undefined })
		expect(logs[0]).toContain('timeout')
	})

	test('gives up on a body that stops arriving within the time limit', async () => {
		const { source, logs } = setup(
			[
				(init) =>
					new Response(
						new ReadableStream({
							start(controller) {
								controller.enqueue(
									new TextEncoder().encode('{"schemaVersion":'),
								)
								init.signal?.addEventListener('abort', () => {
									controller.error(new DOMException('aborted', 'AbortError'))
								})
							},
						}),
						{ status: 200 },
					),
			],
			{ timeoutMs: 20 },
		)
		expect(await source.get()).toEqual({ configured: true, catalog: undefined })
		expect(logs[0]).toContain('timeout')
	})

	test('rejects a body over 1 MiB, by Content-Length and by actually counting bytes', async () => {
		const padded = (size: number) => {
			const bytes = new Uint8Array(size).fill(0x20)
			bytes.set(new TextEncoder().encode(catalogBody()))
			return bytes
		}
		const declared = new Response('{}', {
			status: 200,
			headers: { 'content-length': String(MENU_CATALOG_MAX_BODY_BYTES + 1) },
		})
		const exact = setup([() => ok(padded(MENU_CATALOG_MAX_BODY_BYTES))])
		const accepted = await exact.source.get()
		expect(accepted.configured && accepted.catalog).toBeDefined()

		const over = setup([() => ok(padded(MENU_CATALOG_MAX_BODY_BYTES + 1))])
		expect(await over.source.get()).toEqual({
			configured: true,
			catalog: undefined,
		})
		expect(over.logs[0]).toContain('too-large')

		const lying = setup([() => declared])
		expect(await lying.source.get()).toEqual({
			configured: true,
			catalog: undefined,
		})
		expect(lying.logs[0]).toContain('too-large')
	})

	test('never puts the URL, its host, or the body in logs, even when the transport error contains them', async () => {
		const { source, logs, advance } = setup([
			() =>
				Promise.reject(
					new TypeError(`fetch failed for ${CATALOG_URL}`, {
						cause: new Error('getaddrinfo ENOTFOUND catalog.example.com'),
					}),
				),
			() => ok('{"schemaVersion":1,"items":[{"code":"leaky-code"}]}'),
		])
		await source.get()
		advance(MENU_CATALOG_MIN_FETCH_INTERVAL_MS)
		await source.get()
		const text = logs.join('\n')
		expect(text).toContain('network')
		for (const secret of [
			'catalog.example.com',
			'private-path',
			'leaky-code',
		]) {
			expect(text).not.toContain(secret)
		}
	})

	test('logs the first failure and then every tenth, not each attempt', async () => {
		const { source, logs, advance } = setup([
			() => new Response('', { status: 500 }),
		])
		for (let attempt = 0; attempt < 21; attempt++) {
			await source.get()
			advance(MENU_CATALOG_MIN_FETCH_INTERVAL_MS)
		}
		expect(logs).toHaveLength(3)
		expect(logs[1]).toContain('連続10回')
		expect(logs[2]).toContain('連続20回')
	})
})
