import { type IAudioMetadata, parseBlob, parseWebStream } from 'music-metadata'
import type React from 'react'
import { memo, useCallback, useEffect, useRef, useState } from 'react'
import { getCurrentRandomBgm } from '../lib/bgm'
import { Constants, getBgmVolume } from '../lib/constants'
import { getCurrentSection, SectionType } from '../lib/time-table'
import BgmLabel from './BgmLabel'

/**
 * BGM の読み込み・再生に連続して失敗した場合に、すぐに次の曲へ切り替えるのをやめるまでの回数。
 * 以後は BGM_RETRY_DELAY_MS の間隔で試し続ける。再生に成功すると 0 に戻る。
 */
export const MAX_CONSECUTIVE_BGM_ERRORS = 5
export const BGM_RETRY_DELAY_MS = 30_000
/** 曲の選択と、曲名の読み取りを待つ上限 */
export const BGM_FETCH_TIMEOUT_MS = 30_000
/**
 * 再生位置が進まないとき、失敗とみなすまでの時間の目安。曲の選択を待つ上限より長くする。
 * 確認の周期は曲を設定しても変えないため、実際には最大で確認1回分だけ短くなる。
 */
export const BGM_STALL_LIMIT_MS = 90_000
const STALL_CHECK_INTERVAL_MS = 10_000
const MAX_STALLED_CHECKS = BGM_STALL_LIMIT_MS / STALL_CHECK_INTERVAL_MS

const DEFAULT_TITLE = 'BGM TITLE'
const DEFAULT_ARTIST = 'BGM ARTIST'

const readMetadata = async (
	src: string,
	signal: AbortSignal,
): Promise<IAudioMetadata> => {
	const response = await fetch(src, { signal })
	if (!response.ok) {
		throw new Error(
			`Failed to fetch audio: ${response.status} ${response.statusText}`,
		)
	}
	if (!response.body) {
		// Fall back on Blob if web stream is not supported
		return parseBlob(await response.blob())
	}
	const contentLength = response.headers.get('Content-Length')
	return parseWebStream(response.body, {
		mimeType: response.headers.get('Content-Type') ?? undefined,
		size: contentLength ? Number.parseInt(contentLength, 10) : undefined,
	})
}

/** 上限の時間を過ぎるか、parent が中断されたら、run に渡した signal を中断する。 */
const withTimeout = async <T,>(
	parent: AbortSignal,
	run: (signal: AbortSignal) => Promise<T>,
): Promise<T> => {
	const controller = new AbortController()
	const abort = () => controller.abort()
	const timeoutId = window.setTimeout(abort, BGM_FETCH_TIMEOUT_MS)
	parent.addEventListener('abort', abort)
	try {
		return await run(controller.signal)
	} finally {
		window.clearTimeout(timeoutId)
		parent.removeEventListener('abort', abort)
	}
}

const BgmPlayer: React.FC = () => {
	const [lastSectionType, setLastSectionType] = useState('')
	const [audioTitle, setAudioTitle] = useState(DEFAULT_TITLE)
	const [audioArtist, setAudioArtist] = useState(DEFAULT_ARTIST)

	const bgmAudioRef = useRef<HTMLAudioElement>(null)
	const chimeSingleRef = useRef<HTMLAudioElement>(null)
	const chimeDoubleRef = useRef<HTMLAudioElement>(null)

	// マウント時に一度だけチャイム用 audio 要素の error ハンドラ登録と読み込みを実行する
	useEffect(() => {
		const chimeList = [chimeSingleRef.current, chimeDoubleRef.current]
		const cleanupFns: Array<() => void> = []
		for (const chime of chimeList) {
			if (!chime) continue
			const handleError = () => {
				console.error(`error loading: ${chime.src}`)
			}
			chime.addEventListener('error', handleError)
			cleanupFns.push(() => {
				chime.removeEventListener('error', handleError)
			})
			if (!chime.src) {
				console.error(`invalid chime src: ${chime.src}`)
				continue
			}
			chime.load()
		}
		console.log('checking chime audio files.')

		return () => {
			for (const cleanup of cleanupFns) {
				cleanup()
			}
		}
	}, [])

	const playChimeSingle = useCallback(() => {
		const el = chimeSingleRef.current
		if (el) {
			el.volume = Constants.chimeVolume
			void el.play().catch((err) => {
				console.error('Chime single play failed:', err)
			})
		}
	}, [])

	const playChimeDouble = useCallback(() => {
		const el = chimeDoubleRef.current
		if (el) {
			el.volume = Constants.chimeVolume
			void el.play().catch((err) => {
				console.error('Chime double play failed:', err)
			})
		}
	}, [])

	const updateState = useCallback(() => {
		const currentSection = getCurrentSection()

		// 休憩時間から作業時間に変わるタイミングでチャイムを再生
		if (
			lastSectionType === SectionType.Break &&
			currentSection.sectionType === SectionType.Study
		) {
			playChimeSingle()
		}
		// 作業時間から休憩時間に変わるタイミングでチャイムを再生
		if (
			lastSectionType === SectionType.Study &&
			currentSection.sectionType === SectionType.Break
		) {
			playChimeDouble()
		}
		setLastSectionType(currentSection.sectionType)
	}, [lastSectionType, playChimeSingle, playChimeDouble])

	// BGM を流し続ける。曲が終わったら次へ進み、失敗しても止まったままにしない。
	useEffect(() => {
		const audio = bgmAudioRef.current
		if (!audio) {
			console.error('BGM audio element ref is not attached.')
			return
		}
		/** 選んで流している途中の回。中断した回の、遅れて届いた結果や失敗は使わない。 */
		let current = new AbortController()
		/** いま選んだ曲を audio に設定し終えていて、まだ失敗していないか */
		let isTrackActive = false
		let consecutiveErrors = 0
		/** 間隔を空けた再試行の予約。ある間は、止まっていても失敗を数えない。 */
		let retryTimeoutId: number | undefined
		let lastPosition = 0
		// 経過時間でなく確認の回数で数え、PC のスリープ明けに失敗とみなさない。
		let stalledChecks = 0

		const watchProgressFrom = (position: number) => {
			lastPosition = position
			stalledChecks = 0
		}

		const cancelRetry = () => {
			window.clearTimeout(retryTimeoutId)
			retryTimeoutId = undefined
		}

		/** 再試行を待つ間に再生が戻ったら、その曲を続ける。 */
		const keepRecoveredTrack = () => {
			cancelRetry()
			consecutiveErrors = 0
			isTrackActive = true
			watchProgressFrom(audio.currentTime)
		}

		const playNext = async () => {
			cancelRetry()
			current.abort()
			current = new AbortController()
			const { signal } = current
			isTrackActive = false
			watchProgressFrom(audio.currentTime)
			try {
				const src = await withTimeout(signal, getCurrentRandomBgm)
				if (signal.aborted) {
					return
				}
				// autoplay は曲名を読み取る前に始まることがあるため、先に音量を決める。
				audio.volume = getBgmVolume()
				audio.src = src
				isTrackActive = true
				watchProgressFrom(0)

				// 曲名を読み取れなくても、曲は流す。
				const metadata = await withTimeout(signal, (fetchSignal) =>
					readMetadata(audio.src, fetchSignal),
				).catch((error) => {
					if (!signal.aborted) {
						console.error('Failed to parse metadata:', error)
					}
					return undefined
				})
				if (signal.aborted) {
					return
				}
				setAudioTitle(metadata?.common.title ?? DEFAULT_TITLE)
				setAudioArtist(metadata?.common.artist ?? DEFAULT_ARTIST)
				await audio.play()
			} catch (error) {
				if (!signal.aborted) {
					console.error('Failed to play audio:', error)
					recoverFromFailure()
				}
			}
		}

		const recoverFromFailure = () => {
			// 同じ失敗が play() の拒否と error イベントの両方で届いても、1回だけ数える。
			current.abort()
			isTrackActive = false
			consecutiveErrors += 1
			if (consecutiveErrors < MAX_CONSECUTIVE_BGM_ERRORS) {
				void playNext()
				return
			}
			console.error(
				`BGM failed ${consecutiveErrors.toString()} times in a row; retrying later.`,
			)
			cancelRetry()
			watchProgressFrom(audio.currentTime)
			retryTimeoutId = window.setTimeout(() => {
				if (audio.currentTime > lastPosition) {
					keepRecoveredTrack()
				} else {
					void playNext()
				}
			}, BGM_RETRY_DELAY_MS)
		}

		const handleEnded = () => {
			setAudioTitle(DEFAULT_TITLE)
			setAudioArtist(DEFAULT_ARTIST)
			void playNext()
		}
		const handleError = () => {
			// 次の曲を選んでいる間と、再試行を待つ間は、前の曲の失敗を数えない。
			if (!isTrackActive) {
				return
			}
			console.error(`Error loading audio file: ${audio.src}`)
			recoverFromFailure()
		}
		const handlePlaying = () => {
			consecutiveErrors = 0
		}
		// 読み込みが途中で止まると、error も ended も届かず、play() も終わらない。
		// timeupdate は位置が同じままでも届くことがあるため、再生位置そのものを見る。
		const checkProgress = () => {
			const isWaitingForRetry = retryTimeoutId !== undefined
			if (audio.currentTime > lastPosition) {
				if (isWaitingForRetry) {
					keepRecoveredTrack()
				} else {
					watchProgressFrom(audio.currentTime)
				}
				return
			}
			if (isWaitingForRetry) {
				return
			}
			stalledChecks += 1
			if (stalledChecks >= MAX_STALLED_CHECKS) {
				console.error(`BGM stalled: ${audio.src}`)
				recoverFromFailure()
			}
		}
		const stallCheckId = window.setInterval(
			checkProgress,
			STALL_CHECK_INTERVAL_MS,
		)
		audio.addEventListener('ended', handleEnded)
		audio.addEventListener('error', handleError)
		audio.addEventListener('playing', handlePlaying)
		void playNext()
		return () => {
			// 待っている途中の処理が、外れた audio を操作しないようにする。
			current.abort()
			cancelRetry()
			window.clearInterval(stallCheckId)
			audio.removeEventListener('ended', handleEnded)
			audio.removeEventListener('error', handleError)
			audio.removeEventListener('playing', handlePlaying)
			audio.pause()
		}
	}, [])

	useEffect(() => {
		const intervalId = setInterval(() => updateState(), 1000)
		return () => {
			clearInterval(intervalId)
		}
	}, [updateState])

	return (
		<>
			<audio ref={bgmAudioRef} autoPlay>
				<track kind="captions" />
			</audio>
			<audio ref={chimeSingleRef} src={Constants.chimeSingleFilePath}>
				<track kind="captions" />
			</audio>
			<audio ref={chimeDoubleRef} src={Constants.chimeDoubleFilePath}>
				<track kind="captions" />
			</audio>
			<BgmLabel title={audioTitle} artist={audioArtist} />
		</>
	)
}

export default memo(BgmPlayer)
