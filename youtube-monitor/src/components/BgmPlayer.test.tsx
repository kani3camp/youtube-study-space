import { act, cleanup, render, screen } from '@testing-library/react'
import { type IAudioMetadata, parseBlob } from 'music-metadata'
import { Constants, getBgmVolume } from '../lib/constants'
import BgmPlayer, {
	BGM_FETCH_TIMEOUT_MS,
	BGM_RETRY_DELAY_MS,
	BGM_STALL_LIMIT_MS,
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

/** jsdom は再生しないため、再生位置を試験から決められるようにする。 */
const controlPosition = (audio: HTMLAudioElement) => {
	let position = 0
	Object.defineProperty(audio, 'currentTime', { get: () => position })
	return {
		advance: (seconds: number) => {
			position += seconds
		},
	}
}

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
		vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(
			() => undefined,
		)
	})

	afterEach(() => {
		// 外すときの pause() も差し替えたままにする。
		cleanup()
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

		test('moves on only when the position stops advancing, however long the track is', async () => {
			const { container } = render(<BgmPlayer />)
			const bgmAudio = container.querySelector('audio') as HTMLAudioElement
			const position = controlPosition(bgmAudio)
			for (let i = 0; i < 60; i++) {
				await vi.advanceTimersByTimeAsync(10_000)
				position.advance(10)
			}
			expect(getRandomBgm).toHaveBeenCalledOnce()

			// 位置が同じままのイベントは、進んだとみなさない。
			for (let i = 0; i < 11; i++) {
				await vi.advanceTimersByTimeAsync(10_000)
				bgmAudio.dispatchEvent(new Event('timeupdate'))
			}
			expect(getRandomBgm).toHaveBeenCalledTimes(2)
		})

		test('gives a track the whole stall limit even when choosing it was slow', async () => {
			getRandomBgm.mockImplementationOnce(
				() =>
					new Promise((resolve) => {
						setTimeout(() => resolve('/bgm/slow.mp3'), 25_000)
					}),
			)
			render(<BgmPlayer />)
			await vi.advanceTimersByTimeAsync(25_000 + BGM_STALL_LIMIT_MS - 10_000)
			expect(getRandomBgm).toHaveBeenCalledOnce()
			await vi.advanceTimersByTimeAsync(10_000)
			expect(getRandomBgm).toHaveBeenCalledTimes(2)
		})

		test('keeps a single retry while every track stalls', async () => {
			render(<BgmPlayer />)
			// 90秒の停滞が5回続き、30秒待ってから6曲目を選ぶ。
			await vi.advanceTimersByTimeAsync(500_000)
			expect(getRandomBgm).toHaveBeenCalledTimes(6)
		})

		test('does nothing after unmounting while waiting to retry', async () => {
			const { container, unmount } = render(<BgmPlayer />)
			const bgmAudio = container.querySelector('audio') as HTMLAudioElement
			await vi.advanceTimersByTimeAsync(470_000)
			expect(getRandomBgm).toHaveBeenCalledTimes(5)
			const numPlays = countBgmPlays()

			unmount()
			expect(vi.mocked(bgmAudio.pause).mock.contexts).toContain(bgmAudio)
			expect(vi.getTimerCount()).toBe(0)
			await vi.advanceTimersByTimeAsync(60_000)
			expect(getRandomBgm).toHaveBeenCalledTimes(5)
			expect(countBgmPlays()).toBe(numPlays)
		})

		test('moves on once when the track ends late while waiting to retry', async () => {
			const { container } = render(<BgmPlayer />)
			const bgmAudio = container.querySelector('audio') as HTMLAudioElement
			const position = controlPosition(bgmAudio)
			await vi.advanceTimersByTimeAsync(465_000)
			expect(getRandomBgm).toHaveBeenCalledTimes(5)

			await act(async () => {
				bgmAudio.dispatchEvent(new Event('ended'))
				await vi.advanceTimersByTimeAsync(0)
			})
			expect(getRandomBgm).toHaveBeenCalledTimes(6)
			for (let i = 0; i < 12; i++) {
				position.advance(10)
				await vi.advanceTimersByTimeAsync(10_000)
			}
			expect(getRandomBgm).toHaveBeenCalledTimes(6)
		})

		// 5秒の時点で失敗を重ね、再試行を35秒に予約する。再生位置の確認は10秒ごと。
		test.each([
			['is found by a progress check', 15],
			['is found only when the retry fires', 34],
		])(
			'keeps a track whose recovery %s, and still watches it',
			async (_, recoversAt) => {
				const { container } = render(<BgmPlayer />)
				const bgmAudio = container.querySelector('audio') as HTMLAudioElement
				const position = controlPosition(bgmAudio)
				await vi.advanceTimersByTimeAsync(5_000)
				for (let i = 0; i < MAX_CONSECUTIVE_BGM_ERRORS; i++) {
					bgmAudio.dispatchEvent(new Event('error'))
					await vi.advanceTimersByTimeAsync(0)
				}
				await vi.advanceTimersByTimeAsync((recoversAt - 5) * 1000)
				for (let i = 0; i < 120; i++) {
					position.advance(1)
					await vi.advanceTimersByTimeAsync(1000)
				}
				expect(getRandomBgm).toHaveBeenCalledTimes(MAX_CONSECUTIVE_BGM_ERRORS)

				await act(async () => {
					bgmAudio.dispatchEvent(new Event('error'))
					await vi.advanceTimersByTimeAsync(0)
				})
				expect(getRandomBgm).toHaveBeenCalledTimes(
					MAX_CONSECUTIVE_BGM_ERRORS + 1,
				)
			},
		)

		test.each([
			['the track', false],
			['the title', true],
		])(
			'aborts fetching %s on unmount without reporting a failure',
			async (_, isChosen) => {
				const signals: AbortSignal[] = []
				const pending = (signal?: AbortSignal | null) =>
					new Promise<never>((_resolve, reject) => {
						if (signal) {
							signals.push(signal)
							signal.addEventListener('abort', () =>
								reject(new DOMException('aborted', 'AbortError')),
							)
						}
					})
				if (isChosen) {
					vi.mocked(fetch).mockImplementation((_input, init) =>
						pending(init?.signal),
					)
				} else {
					getRandomBgm.mockImplementation(pending)
				}
				const { unmount } = render(<BgmPlayer />)
				await vi.advanceTimersByTimeAsync(0)
				expect(signals.map((signal) => signal.aborted)).toEqual([false])
				vi.mocked(console.error).mockClear()

				unmount()
				await vi.advanceTimersByTimeAsync(0)
				expect(signals.map((signal) => signal.aborted)).toEqual([true])
				expect(console.error).not.toHaveBeenCalled()
			},
		)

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
