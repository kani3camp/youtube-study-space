import Image, { type ImageProps } from 'next/image'
import { type FC, useEffect, useState } from 'react'
import type { ImageFailures, ImageResult } from '../hooks/use-scene-images'

/** 最初の失敗から読み込み直すまでの時間。失敗のたびに2倍に延ばす。 */
export const IMAGE_RETRY_DELAY_MS = 5_000
const MAX_RETRY_DELAY_MS = 5 * 60 * 1000

const getRetryDelayMs = (numFailures: number): number =>
	Math.min(IMAGE_RETRY_DELAY_MS * 2 ** (numFailures - 1), MAX_RETRY_DELAY_MS)

type SceneImageProps = Omit<
	ImageProps,
	'src' | 'alt' | 'onLoad' | 'onError'
> & {
	src: string
	failures: ImageFailures
	onSettle: (image: string, result: ImageResult) => void
	[dataAttribute: `data-${string}`]: string | number | boolean
}

/**
 * 3Dで描いた部屋の画像1枚。失敗した間は何も出さず、間隔を空けて読み込み直す。
 * 部屋が対象から外れて取り除かれるとタイマーは止まるが、次に読み込んでよい時刻は
 * failures に残り、対象に戻ったときに続きから待つ。
 *
 * unoptimized にするのは、灯りの絵の黒い部分が正確な黒でないと部屋全体が白っぽく
 * なり、再圧縮できないため。decoding="sync" は、ページが切り替わったときに部屋・
 * 灯り・座席を同時に出すため。
 */
const SceneImage: FC<SceneImageProps> = ({
	src,
	failures,
	onSettle,
	...imageProps
}) => {
	const [isWaiting, setIsWaiting] = useState(
		() => (failures.get(src)?.retryAt ?? 0) > performance.now(),
	)

	useEffect(() => {
		if (!isWaiting) {
			return
		}
		// 待っている途中で対象に戻ったときも、失敗中と伝えて代わりの絵を選べるようにする。
		onSettle(src, 'failed')
		const retryAt = failures.get(src)?.retryAt ?? 0
		const timeoutId = window.setTimeout(
			() => setIsWaiting(false),
			Math.max(0, retryAt - performance.now()),
		)
		return () => window.clearTimeout(timeoutId)
	}, [isWaiting, src, failures, onSettle])

	if (isWaiting) {
		return null
	}
	return (
		<Image
			{...imageProps}
			src={src}
			alt=""
			unoptimized={true}
			loading="eager"
			decoding="sync"
			onLoad={() => {
				failures.delete(src)
				onSettle(src, 'loaded')
			}}
			onError={() => {
				console.error(`failed to load room scene image: ${src}`)
				const numFailures = (failures.get(src)?.numFailures ?? 0) + 1
				failures.set(src, {
					numFailures,
					retryAt: performance.now() + getRetryDelayMs(numFailures),
				})
				setIsWaiting(true)
			}}
		/>
	)
}

export default SceneImage
