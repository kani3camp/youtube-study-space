import Image, { type ImageProps } from 'next/image'
import { type FC, useEffect, useState } from 'react'
import type { ImageResult } from '../hooks/use-scene-images'

/** 最初の失敗から読み込み直すまでの時間。失敗のたびに2倍に延ばす。 */
export const IMAGE_RETRY_DELAY_MS = 5_000
const MAX_RETRY_DELAY_MS = 5 * 60 * 1000

type SceneImageProps = Omit<
	ImageProps,
	'src' | 'alt' | 'onLoad' | 'onError'
> & {
	src: string
	onSettle: (image: string, result: ImageResult) => void
	[dataAttribute: `data-${string}`]: string | number | boolean
}

/**
 * 3Dで描いた部屋の画像1枚。失敗した間は何も出さず、間隔を空けて読み込み直す。
 * 部屋が対象から外れて取り除かれると、待ち時間も終わる。
 *
 * unoptimized にするのは、灯りの絵の黒い部分が正確な黒でないと部屋全体が白っぽく
 * なり、再圧縮できないため。decoding="sync" は、ページが切り替わったときに部屋・
 * 灯り・座席を同時に出すため。
 */
const SceneImage: FC<SceneImageProps> = ({ src, onSettle, ...imageProps }) => {
	const [numFailures, setNumFailures] = useState(0)
	const [isFailed, setIsFailed] = useState(false)

	useEffect(() => {
		if (!isFailed) {
			return
		}
		const timeoutId = window.setTimeout(
			() => setIsFailed(false),
			Math.min(
				IMAGE_RETRY_DELAY_MS * 2 ** (numFailures - 1),
				MAX_RETRY_DELAY_MS,
			),
		)
		return () => window.clearTimeout(timeoutId)
	}, [isFailed, numFailures])

	if (isFailed) {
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
			onLoad={() => onSettle(src, 'loaded')}
			onError={() => {
				console.error(`failed to load room scene image: ${src}`)
				setIsFailed(true)
				setNumFailures((current) => current + 1)
				onSettle(src, 'failed')
			}}
		/>
	)
}

export default SceneImage
