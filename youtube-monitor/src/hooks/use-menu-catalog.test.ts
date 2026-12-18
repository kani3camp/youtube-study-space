import { act, renderHook } from '@testing-library/react'
import {
	MENU_CATALOG_ENDPOINT,
	MENU_CATALOG_REFRESH_MS,
	MENU_CATALOG_REQUEST_TIMEOUT_MS,
	MENU_CATALOG_RETRY_MS,
	useMenuCatalog,
} from './use-menu-catalog'

const wireItem = (number: number, overrides: Record<string, unknown> = {}) => ({
	number,
	code: `item-${number}`,
	names: { ja: `品${number}` },
	image: `https://images.example.com/item-${number}.svg`,
	onSale: true,
	...overrides,
})
const wire = (...items: unknown[]) => ({ schemaVersion: 1, items })
const configured = (catalog: unknown) => ({ configured: true, catalog })

const jsonResponse = (body: unknown, status = 200) =>
	new Response(JSON.stringify(body), { status })

describe('useMenuCatalog', () => {
	let fetchMock: ReturnType<typeof vi.fn>

	beforeEach(() => {
		vi.useFakeTimers()
		fetchMock = vi.fn()
		vi.stubGlobal('fetch', fetchMock)
	})
	afterEach(() => {
		vi.useRealTimers()
		vi.unstubAllGlobals()
	})

	/** 保留中の問い合わせと、そのあとの状態更新をすべて流す。 */
	const flush = () => act(async () => vi.advanceTimersByTimeAsync(0))
	const advance = (ms: number) =>
		act(async () => vi.advanceTimersByTimeAsync(ms))
	const catalogNumbers = (state: ReturnType<typeof useMenuCatalog>) =>
		state.mode === 'catalog'
			? state.catalog?.items.map((item) => item.number)
			: state.mode
	const render = () => renderHook(() => useMenuCatalog(true))

	test('uses Firestore from the first render, without asking the server, when no URL is configured', async () => {
		fetchMock.mockRejectedValue(new TypeError('must not be called'))
		const { result } = renderHook(() => useMenuCatalog(false))
		expect(result.current).toEqual({ mode: 'firestore' })
		await flush()
		await advance(MENU_CATALOG_REFRESH_MS * 5)
		expect(result.current).toEqual({ mode: 'firestore' })
		expect(fetchMock).not.toHaveBeenCalled()
	})

	test('uses the catalog from the first render, with nothing to show until it is read, when a URL is configured', async () => {
		fetchMock.mockResolvedValue(jsonResponse(configured(wire(wireItem(1)))))
		const { result } = render()
		expect(result.current).toEqual({ mode: 'catalog', catalog: undefined })
		await flush()
		expect(catalogNumbers(result.current)).toEqual([1])
		expect(fetchMock).toHaveBeenCalledWith(
			MENU_CATALOG_ENDPOINT,
			expect.objectContaining({ cache: 'no-store' }),
		)
	})

	test('reads the catalog and refreshes it every 60 seconds', async () => {
		fetchMock
			.mockResolvedValueOnce(jsonResponse(configured(wire(wireItem(1)))))
			.mockResolvedValueOnce(
				jsonResponse(configured(wire(wireItem(1), wireItem(116)))),
			)
		const { result } = render()
		await flush()
		expect(catalogNumbers(result.current)).toEqual([1])

		await advance(MENU_CATALOG_REFRESH_MS - 1)
		expect(fetchMock).toHaveBeenCalledTimes(1)
		await advance(1)
		expect(fetchMock).toHaveBeenCalledTimes(2)
		expect(catalogNumbers(result.current)).toEqual([1, 116])
	})

	test('keeps the same state object when a refresh returns the same content', async () => {
		fetchMock.mockImplementation(() =>
			Promise.resolve(jsonResponse(configured(wire(wireItem(1), wireItem(2))))),
		)
		const { result } = render()
		await flush()
		const first = result.current
		await advance(MENU_CATALOG_REFRESH_MS * 3)
		expect(fetchMock).toHaveBeenCalledTimes(4)
		expect(result.current).toBe(first)
	})

	test('replaces the state when a refresh changes an item, including only its sale status', async () => {
		fetchMock
			.mockResolvedValueOnce(jsonResponse(configured(wire(wireItem(1)))))
			.mockResolvedValueOnce(
				jsonResponse(configured(wire(wireItem(1, { onSale: false })))),
			)
		const { result } = render()
		await flush()
		const first = result.current
		await advance(MENU_CATALOG_REFRESH_MS)
		expect(result.current).not.toBe(first)
		expect(
			result.current.mode === 'catalog' &&
				result.current.catalog?.items[0].onSale,
		).toBe(false)
	})

	test('keeps the last catalog when a refresh fails, returns an error, or is broken, and recovers', async () => {
		fetchMock
			.mockResolvedValueOnce(jsonResponse(configured(wire(wireItem(1)))))
			.mockRejectedValueOnce(new TypeError('network down'))
			.mockResolvedValueOnce(jsonResponse({ error: 'x' }, 500))
			.mockResolvedValueOnce(
				new Response('<html>proxy error</html>', { status: 200 }),
			)
			.mockResolvedValueOnce(jsonResponse(configured(wire())))
			.mockResolvedValueOnce(
				jsonResponse(configured(wire(wireItem(2), wireItem(2)))),
			)
			.mockResolvedValueOnce(jsonResponse(configured(null)))
			.mockResolvedValueOnce(jsonResponse(configured(wire(wireItem(7)))))
		const { result } = render()
		await flush()
		const loaded = result.current
		for (let attempt = 0; attempt < 6; attempt++) {
			await advance(MENU_CATALOG_REFRESH_MS)
			expect(catalogNumbers(result.current), `attempt ${attempt}`).toEqual([1])
			// 読み込み済みなら、未取得の応答や壊れた一覧で状態を作り直さない（むだな再描画を避ける）。
			expect(result.current, `attempt ${attempt}`).toBe(loaded)
		}
		await advance(MENU_CATALOG_REFRESH_MS)
		expect(catalogNumbers(result.current)).toEqual([7])
	})

	test('shows nothing, never Firestore, while a configured catalog cannot be read yet, and retries sooner', async () => {
		fetchMock
			.mockResolvedValueOnce(jsonResponse(configured(null)))
			.mockResolvedValueOnce(jsonResponse({ error: 'x' }, 503))
			.mockRejectedValueOnce(new TypeError('network down'))
			.mockResolvedValueOnce(new Response('<html>', { status: 200 }))
			.mockResolvedValueOnce(jsonResponse(configured(wire(wireItem(5)))))
		const { result } = render()
		await flush()
		for (let attempt = 0; attempt < 4; attempt++) {
			expect(result.current, `attempt ${attempt}`).toEqual({
				mode: 'catalog',
				catalog: undefined,
			})
			await advance(MENU_CATALOG_RETRY_MS)
		}
		expect(catalogNumbers(result.current)).toEqual([5])
	})

	test('switches to Firestore if the server says no URL is configured, and stops asking', async () => {
		fetchMock.mockResolvedValue(jsonResponse({ configured: false }))
		const { result } = render()
		await flush()
		expect(result.current).toEqual({ mode: 'firestore' })
		await advance(MENU_CATALOG_REFRESH_MS * 5)
		expect(fetchMock).toHaveBeenCalledTimes(1)
	})

	test('does not trust a response with an invalid shape', async () => {
		fetchMock.mockResolvedValue(jsonResponse({ configured: 'yes' }))
		const { result } = render()
		await flush()
		expect(result.current).toEqual({ mode: 'catalog', catalog: undefined })
	})

	test('gives up on a request that never completes and asks again', async () => {
		fetchMock
			.mockImplementationOnce(
				(_url: string, init: RequestInit) =>
					new Promise((_resolve, reject) => {
						init.signal?.addEventListener('abort', () =>
							reject(new DOMException('aborted', 'AbortError')),
						)
					}),
			)
			.mockResolvedValueOnce(jsonResponse(configured(wire(wireItem(1)))))
		const { result } = render()
		await advance(MENU_CATALOG_REQUEST_TIMEOUT_MS)
		expect(result.current).toEqual({ mode: 'catalog', catalog: undefined })
		await advance(MENU_CATALOG_RETRY_MS)
		expect(catalogNumbers(result.current)).toEqual([1])
	})

	test('stops polling and aborts the request when unmounted', async () => {
		fetchMock.mockResolvedValue(jsonResponse(configured(wire(wireItem(1)))))
		const { unmount } = render()
		await flush()
		unmount()
		await advance(MENU_CATALOG_REFRESH_MS * 3)
		expect(fetchMock).toHaveBeenCalledTimes(1)
	})
})
