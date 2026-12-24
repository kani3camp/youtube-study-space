import {
	createDesiredMaxSeatsSender,
	MAX_SEATS_REQUEST_TIMEOUT_MS,
	MAX_SEATS_RETRY_BASE_DELAY_MS,
	MAX_SEATS_RETRY_MAX_DELAY_MS,
} from './desired-max-seats-sender'

const seats = (general: number) => ({ general, member: 5 })
const sync = { isCurrent: true }
const ok = () => new Response('{}', { status: 200 })
const sentGeneralSeats = () =>
	vi
		.mocked(fetch)
		.mock.calls.map(
			([, init]) => JSON.parse(String(init?.body)).desired_max_seats,
		)
const advance = (milliseconds: number) =>
	vi.advanceTimersByTimeAsync(milliseconds)

describe('desired max seats sender', () => {
	beforeEach(() => {
		vi.useFakeTimers()
		vi.stubEnv('NEXT_PUBLIC_API_KEY', 'ci-dummy-api-key')
		vi.stubGlobal(
			'fetch',
			vi.fn().mockImplementation(async () => ok()),
		)
		vi.spyOn(console, 'log').mockImplementation(() => undefined)
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
	})
	afterEach(() => {
		vi.useRealTimers()
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
		vi.unstubAllEnvs()
	})

	test('sends the request as a POST with the API key', async () => {
		createDesiredMaxSeatsSender().request(seats(100), sync)
		await advance(0)
		const [, init] = vi.mocked(fetch).mock.calls[0]
		expect(init?.method).toBe('POST')
		expect(new Headers(init?.headers).get('x-api-key')).toBe('ci-dummy-api-key')
	})

	test('sends only the latest value after the request in flight', async () => {
		let finish: (response: Response) => void = () => undefined
		vi.mocked(fetch).mockReturnValueOnce(
			new Promise((resolve) => {
				finish = resolve
			}),
		)
		const sender = createDesiredMaxSeatsSender()
		for (const general of [100, 110, 120]) {
			sender.request(seats(general), sync)
		}
		await advance(0)
		expect(sentGeneralSeats()).toEqual([100])

		finish(ok())
		await advance(0)
		expect(sentGeneralSeats()).toEqual([100, 120])
	})

	test('sends again on the next change, so a value the Bot turned down is asked for again', async () => {
		const sender = createDesiredMaxSeatsSender()
		sender.request(seats(100), sync)
		await advance(0)
		sender.request(seats(100), sync)
		await advance(0)
		expect(sentGeneralSeats()).toEqual([100, 100])
	})

	test('retries a failure with a growing delay instead of on every seat change', async () => {
		vi.mocked(fetch).mockImplementation(async () => {
			throw new TypeError('Failed to fetch')
		})
		const sender = createDesiredMaxSeatsSender()
		// 1秒ごとに席が変わり続ける10分間
		for (let second = 0; second < 600; second++) {
			sender.request(seats(100 + (second % 2)), sync)
			await advance(1_000)
		}
		const numFailures = vi.mocked(fetch).mock.calls.length
		expect(numFailures).toBeGreaterThan(5)
		expect(numFailures).toBeLessThan(20)

		vi.mocked(fetch).mockImplementation(async () => ok())
		sender.request(seats(200), sync)
		await advance(MAX_SEATS_RETRY_MAX_DELAY_MS)
		expect(sentGeneralSeats().slice(numFailures)).toEqual([200])
	})

	test('gives up a request without an answer and sends the latest value', async () => {
		vi.mocked(fetch).mockImplementationOnce(
			(_url, init) =>
				new Promise((_resolve, reject) => {
					init?.signal?.addEventListener('abort', () =>
						reject(new DOMException('aborted', 'AbortError')),
					)
				}),
		)
		const sender = createDesiredMaxSeatsSender()
		sender.request(seats(100), sync)
		sender.request(seats(110), sync)
		await advance(MAX_SEATS_REQUEST_TIMEOUT_MS + MAX_SEATS_RETRY_BASE_DELAY_MS)
		expect(sentGeneralSeats()).toEqual([100, 110])
	})

	test.each([408, 429])(
		'retries the same value after a temporary %i response',
		async (status) => {
			vi.mocked(fetch).mockResolvedValueOnce(new Response('{}', { status }))
			createDesiredMaxSeatsSender().request(seats(100), sync)
			await advance(MAX_SEATS_RETRY_BASE_DELAY_MS)
			expect(sentGeneralSeats()).toEqual([100, 100])
		},
	)

	test('does not retry a value the API rejects', async () => {
		vi.mocked(fetch).mockImplementation(
			async () => new Response('{}', { status: 400 }),
		)
		const sender = createDesiredMaxSeatsSender()
		sender.request(seats(100), sync)
		await advance(10 * MAX_SEATS_RETRY_MAX_DELAY_MS)
		expect(sentGeneralSeats()).toEqual([100])
	})

	test('keeps the retry delay when the request is withdrawn and a new value arrives', async () => {
		vi.mocked(fetch).mockRejectedValueOnce(new TypeError('Failed to fetch'))
		const sender = createDesiredMaxSeatsSender()
		sender.request(seats(100), sync)
		await advance(0)
		sender.request(undefined)
		sender.request(seats(120), sync)
		await advance(MAX_SEATS_RETRY_BASE_DELAY_MS - 1)
		expect(sentGeneralSeats()).toEqual([100])
		await advance(1)
		expect(sentGeneralSeats()).toEqual([100, 120])
	})

	test('stops retrying once the seats already match', async () => {
		vi.mocked(fetch).mockRejectedValueOnce(new TypeError('Failed to fetch'))
		const sender = createDesiredMaxSeatsSender()
		sender.request(seats(100), sync)
		await advance(0)
		sender.request(undefined)
		await advance(10 * MAX_SEATS_RETRY_MAX_DELAY_MS)
		expect(sentGeneralSeats()).toEqual([100])
	})
})
