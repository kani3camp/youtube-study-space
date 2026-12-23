import { getCurrentRandomBgm } from './bgm'

const respondWith = (body: unknown) =>
	vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json(body)))

describe('getCurrentRandomBgm', () => {
	beforeEach(() => {
		vi.spyOn(console, 'log').mockImplementation(() => undefined)
	})
	afterEach(() => {
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
	})

	test('returns the path of a track in the audio directory unchanged', async () => {
		respondWith({ file: '/audio/album/曲 1.mp3' })
		await expect(getCurrentRandomBgm()).resolves.toBe('/audio/album/曲 1.mp3')
	})

	test.each([
		{ error: 'No mp3 files found' },
		{ file: 'https://example.com/audio/a.mp3' },
		{ file: '//example.com/audio/a.mp3' },
		{ file: 'javascript:void(0)' },
		{ file: '/audio/../api/bgm' },
		{ file: '/audio/album/%2e%2e/../../images/a.mp3' },
		{ file: 1 },
	])(
		'rejects a response without a track in the audio directory: %j',
		async (body) => {
			respondWith(body)
			await expect(getCurrentRandomBgm()).rejects.toThrow('no bgm file.')
		},
	)
})
