import { useCallback, useEffect, useState } from 'react'
import { getImageRetryDelayMs } from '../lib/image-retry'

/**
 * 読み込めなかった画像を、読み込めるまで間隔を空けて読み込み直す。
 * 返す attempt を画像の key に渡す。増えるのは失敗した画像を読み込み直すときだけで、
 * 読み込めている画像は作り直さない。
 * 隠れている部屋の画像も、次に表示するときに揃っているよう、同じ間隔で読み込み直す。
 */
export const useImageRetry = (
	src: string | undefined,
	/** 変わったら、それまでの失敗を忘れてすぐに読み込む。 */
	resetKey: string | undefined = src,
) => {
	const [state, setState] = useState({ resetKey, attempt: 0, numFailures: 0 })
	const { attempt, numFailures } = state
	if (state.resetKey !== resetKey) {
		setState({
			resetKey,
			attempt: numFailures > 0 ? attempt + 1 : attempt,
			numFailures: 0,
		})
	}

	useEffect(() => {
		if (numFailures === 0) {
			return
		}
		const timeoutId = window.setTimeout(
			() =>
				setState((current) => ({ ...current, attempt: current.attempt + 1 })),
			getImageRetryDelayMs(src, numFailures),
		)
		return () => window.clearTimeout(timeoutId)
	}, [src, numFailures])

	const onError = useCallback(() => {
		// 存在しない画像でもログがあふれないよう、続けて失敗している間は最初の1回だけ出す。
		if (numFailures === 0) {
			console.error(`failed to load image, retrying later: ${src}`)
		}
		setState((current) => ({
			...current,
			numFailures: current.numFailures + 1,
		}))
	}, [numFailures, src])

	const onLoad = useCallback(
		() =>
			setState((current) =>
				current.numFailures === 0 ? current : { ...current, numFailures: 0 },
			),
		[],
	)

	return { attempt, hasFailed: numFailures > 0, onError, onLoad }
}

export type ImageRetry = ReturnType<typeof useImageRetry>
