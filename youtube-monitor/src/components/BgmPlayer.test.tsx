import { act, render, screen } from '@testing-library/react'
import { type IAudioMetadata, parseBlob } from 'music-metadata'
import { Constants, getBgmVolume } from '../lib/constants'
import BgmPlayer, {
	BGM_FETCH_TIMEOUT_MS,
	BGM_RETRY_DELAY_MS,
	MAX_CONSECUTIVE_BGM_ERRORS,
} from './BgmPlayer'

vi.mock('next/font/google', () => ({
	M_PLUS_Rounded_1c: () => ({ style: { fontFamily: 'mock-font' } }),
	Source_Code_Pro: () => ({ style: { fontFamily: 'mock-code-font' } }),
}))
vi.mock('music-metadata', () => ({
	parseBlob: vi.fn(),
	parseWebStream: vi.fn(),
}))

const getRandomBgm = vi.fn<(signal?: AbortSignal) => Promise<string>>()
vi.mock('../lib/bgm', () => ({
	getCurrentRandomBgm: (signal?: AbortSignal) => getRandomBgm(signal),
}))

/** チャイムを除いた、BGM の再生の回数 */
const countBgmPlays = () =>
	vi
		.mocked(HTMLMediaElement.prototype.play)
		.mock.contexts.filter((audio) =>
			(audio as HTMLAudioElement).getAttribute('src')?.startsWith('/bgm/'),
		).length

const flush = () => new Promise((resolve) => setTimeout(resolve, 0))

describe('BgmPlayer', () => {
	beforeEach(() => {
		process.env.NEXT_PUBLIC_DEBUG = 'false'
		getRandomBgm.mockReset()
		// fetch が失敗する状態を作り、audioNext が再生まで進まないようにする
		getRandomBgm.mockResolvedValue('/bgm/a.mp3')
		vi.stubGlobal(
			'fetch',
			vi.fn(() => Promise.reject(new Error('network'))),
		)
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
		vi.spyOn(console, 'log').mockImplementation(() => undefined)
		vi.spyOn(HTMLMediaElement.prototype, 'load').mockImplementation(
			() => undefined,
		)
		vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue(undefined)
	})

	afterEach(() => {
		vi.unstubAllGlobals()
		vi.restoreAllMocks()
	})

	test('does not block the page with alert when a chime fails to load', () => {
		const alert = vi.spyOn(window, 'alert').mockImplementation(() => undefined)
		const { container } = render(<BgmPlayer />)

		for (const audio of container.querySelectorAll('audio')) {
			audio.dispatchEvent(new Event('error'))
		}

		expect(alert).not.toHaveBeenCalled()
	})

	test('stops switching to the next BGM right away after consecutive load errors reach the cap', async () => {
		const { container } = render(<BgmPlayer />)
		const bgmAudio = container.querySelector('audio') as HTMLAudioElement
		await flush()
		const initialCalls = getRandomBgm.mock.calls.length

		for (let i = 0; i < MAX_CONSECUTIVE_BGM_ERRORS + 3; i++) {
			bgmAudio.dispatchEvent(new Event('error'))
			await flush()
		}

		expect(getRandomBgm.mock.calls.length - initialCalls).toBe(
			MAX_CONSECUTIVE_BGM_ERRORS - 1,
		)
	})

	test('a successful playback resets the consecutive error count', async () => {
		const { container } = render(<BgmPlayer />)
		const bgmAudio = container.querySelector('audio') as HTMLAudioElement
		await flush()
		const initialCalls = getRandomBgm.mock.calls.length

		for (let i = 0; i < MAX_CONSECUTIVE_BGM_ERRORS - 1; i++) {
			bgmAudio.dispatchEvent(new Event('error'))
			await flush()
		}
		bgmAudio.dispatchEvent(new Event('playing'))
		bgmAudio.dispatchEvent(new Event('error'))
		await flush()

		expect(getRandomBgm.mock.calls.length - initialCalls).toBe(
			MAX_CONSECUTIVE_BGM_ERRORS,
		)
	})

	describe('when BGM cannot be played for a while', () => {
		beforeEach(() => {
			vi.useFakeTimers()
		})
		afterEach(() => {
			vi.useRealTimers()
		})
		const failingPlay = () =>
			Promise.reject(new DOMException('no source', 'NotSupportedError'))

		test('keeps trying at intervals after a track cannot be chosen, and plays once it can', async () => {
			getRandomBgm.mockRejectedValue(new TypeError('Failed to fetch'))
			const { container } = render(<BgmPlayer />)
			await vi.advanceTimersByTimeAsync(10 * 60_000)
			const numAttempts = getRandomBgm.mock.calls.length
			expect(numAttempts).toBeGreaterThan(20)
			expect(numAttempts).toBeLessThan(30)

			getRandomBgm.mockResolvedValue('/bgm/a.mp3')
			await vi.advanceTimersByTimeAsync(BGM_RETRY_DELAY_MS)
			expect(container.querySelector('audio')).toHaveAttribute(
				'src',
				'/bgm/a.mp3',
			)
			expect(countBgmPlays()).toBe(1)
		})

		test('moves on when choosing the next track never answers', async () => {
			getRandomBgm.mockImplementationOnce(
				(signal) =>
					new Promise((_resolve, reject) => {
						signal?.addEventListener('abort', () =>
							reject(new DOMException('aborted', 'AbortError')),
						)
					}),
			)
			render(<BgmPlayer />)
			await vi.advanceTimersByTimeAsync(BGM_FETCH_TIMEOUT_MS)
			expect(countBgmPlays()).toBe(1)
		})

		test('counts a rejected play and its error event as one failure', async () => {
			vi.mocked(HTMLMediaElement.prototype.play).mockImplementationOnce(
				failingPlay,
			)
			const { container } = render(<BgmPlayer />)
			await act(async () => {
				await vi.advanceTimersByTimeAsync(0)
				container.querySelector('audio')?.dispatchEvent(new Event('error'))
			})
			const numAttempts = getRandomBgm.mock.calls.length
			await vi.advanceTimersByTimeAsync(BGM_RETRY_DELAY_MS * 2)
			expect(getRandomBgm).toHaveBeenCalledTimes(numAttempts)
		})

		test('stops trying after unmount', async () => {
			getRandomBgm.mockRejectedValue(new TypeError('Failed to fetch'))
			const { unmount } = render(<BgmPlayer />)
			await vi.advanceTimersByTimeAsync(0)
			unmount()
			getRandomBgm.mockClear()
			await vi.advanceTimersByTimeAsync(BGM_RETRY_DELAY_MS * 10)
			expect(getRandomBgm).not.toHaveBeenCalled()
		})
	})

	test('plays a track at the BGM volume even when its title cannot be read', async () => {
		const { container } = render(<BgmPlayer />)
		await act(flush)
		expect(HTMLMediaElement.prototype.play).toHaveBeenCalledOnce()
		expect(container.querySelector('audio')?.volume).toBeCloseTo(getBgmVolume())
		expect(screen.getByText('BGM TITLE')).toBeVisible()
	})

	test('removes the BGM audio listeners on unmount', async () => {
		const { container, unmount } = render(<BgmPlayer />)
		const bgmAudio = container.querySelector('audio') as HTMLAudioElement
		await flush()
		const removed = vi.spyOn(bgmAudio, 'removeEventListener')

		unmount()

		expect(removed.mock.calls.map(([type]) => type).sort()).toEqual([
			'ended',
			'error',
			'playing',
		])
	})

	test('does not start playback on an audio element that was unmounted while loading', async () => {
		let resolveBgm: (src: string) => void = () => undefined
		getRandomBgm.mockReturnValue(
			new Promise((resolve) => {
				resolveBgm = resolve
			}),
		)
		const { container, unmount } = render(<BgmPlayer />)
		const bgmAudio = container.querySelector('audio') as HTMLAudioElement

		unmount()
		resolveBgm('/bgm/a.mp3')
		await flush()

		expect(bgmAudio).not.toHaveAttribute('src')
		expect(fetch).not.toHaveBeenCalled()
	})

	test('plays a track with its title and artist, then moves to the next one', async () => {
		vi.stubGlobal(
			'fetch',
			vi.fn(() =>
				Promise.resolve({ ok: true, body: null, blob: async () => new Blob() }),
			),
		)
		const track = (title: string, artist: string) =>
			({ common: { title, artist } }) as IAudioMetadata
		vi.mocked(parseBlob)
			.mockResolvedValueOnce(track('曲1', '作者1'))
			.mockResolvedValueOnce(track('曲2', '作者2'))
		getRandomBgm
			.mockResolvedValueOnce('/bgm/1.mp3')
			.mockResolvedValueOnce('/bgm/2.mp3')

		const { container } = render(<BgmPlayer />)
		const bgmAudio = container.querySelector('audio') as HTMLAudioElement
		expect(await screen.findByText('曲1')).toBeVisible()
		expect(screen.getByText('作者1')).toBeVisible()
		expect(bgmAudio).toHaveAttribute('src', '/bgm/1.mp3')
		expect(bgmAudio.volume).toBeCloseTo(getBgmVolume())
		expect(HTMLMediaElement.prototype.play).toHaveBeenCalledTimes(1)

		act(() => {
			bgmAudio.dispatchEvent(new Event('ended'))
		})
		expect(await screen.findByText('曲2')).toBeVisible()
		expect(bgmAudio).toHaveAttribute('src', '/bgm/2.mp3')
		expect(HTMLMediaElement.prototype.play).toHaveBeenCalledTimes(2)
	})

	test.each([
		['a break starts', '2026-12-12T00:49:58', Constants.chimeDoubleFilePath],
		['work starts again', '2026-12-12T00:24:58', Constants.chimeSingleFilePath],
	])('plays its chime once when %s', (_, startsAt, chimePath) => {
		vi.useFakeTimers({ now: new Date(startsAt) })
		try {
			render(<BgmPlayer />)
			act(() => {
				vi.advanceTimersByTime(1000)
			})
			expect(HTMLMediaElement.prototype.play).not.toHaveBeenCalled()
			for (let i = 0; i < 5; i++) {
				act(() => {
					vi.advanceTimersByTime(1000)
				})
			}
			const played = vi
				.mocked(HTMLMediaElement.prototype.play)
				.mock.contexts.map((audio) =>
					(audio as HTMLAudioElement).getAttribute('src'),
				)
			expect(played).toEqual([chimePath])
		} finally {
			vi.useRealTimers()
		}
	})
})
