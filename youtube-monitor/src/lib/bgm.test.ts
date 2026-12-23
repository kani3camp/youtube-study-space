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

	test.each([
		['/audio/a.mp3', '/audio/a.mp3'],
		['/audio/album/曲 1.mp3', `/audio/album/${encodeURIComponent('曲 1.mp3')}`],
		['/audio/album/No#1?.mp3', '/audio/album/No%231%3F.mp3'],
	])(
		'returns the URL path of %s in the audio directory',
		async (file, path) => {
			respondWith({ file })
			await expect(getCurrentRandomBgm()).resolves.toBe(path)
		},
	)

	test.each([
		{ error: 'No mp3 files found' },
		{ file: 'https://example.com/audio/a.mp3' },
		{ file: '//example.com/audio/a.mp3' },
		{ file: 'javascript:void(0)' },
		{ file: '/audio/../api/bgm' },
		{ file: '/audio/album/../../images/a.mp3' },
		{ file: 1 },
	])(
		'rejects a response without a track in the audio directory: %j',
		async (body) => {
			respondWith(body)
			await expect(getCurrentRandomBgm()).rejects.toThrow('no bgm file.')
		},
	)
})
