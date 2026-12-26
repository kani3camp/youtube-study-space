import Image, { type ImageProps } from 'next/image'
import type { FC } from 'react'
import { useImageRetry } from '../hooks/use-image-retry'

type RetryingImageProps = Omit<ImageProps, 'src' | 'onLoad' | 'onError'> & {
	src: string
	/** 失敗したときに、間隔を空けずに元の画像の URL で読み込み直す回数 */
	numImmediateRetries?: number
}

/** 読み込めなかったとき、読み込めるまで間隔を空けて読み込み直す画像 */
const RetryingImage: FC<RetryingImageProps> = ({
	src,
	numImmediateRetries = 0,
	...imageProps
}) => {
	const { attempt, onError, onLoad } = useImageRetry(src)
	return (
		<Image
			{...imageProps}
			key={attempt}
			src={src}
			onError={({ currentTarget }) => {
				// 間隔を空けた後は、続けて読み込み直すのを1回までにする。
				const limit =
					attempt === 0 ? numImmediateRetries : Math.min(numImmediateRetries, 1)
				const numRetried = Number(currentTarget.dataset.numRetried ?? 0)
				if (numRetried >= limit) {
					onError()
					return
				}
				if (attempt === 0) {
					console.error(`retrying to load image... ${src}`)
				}
				currentTarget.dataset.numRetried = `${numRetried + 1}`
				// next/image が付ける srcset が残っていると、ブラウザは src を候補にしない。
				currentTarget.removeAttribute('srcset')
				// 長時間の稼働で URL の種類が増え続けないよう、時刻ではなく回数を付ける。
				currentTarget.src = `${src}?${numRetried + 1}`
			}}
			onLoad={({ currentTarget }) => {
				// 同じ要素のまま次の画像に変わったとき、前の失敗の回数を引き継がない。
				delete currentTarget.dataset.numRetried
				onLoad()
			}}
		/>
	)
}

export default RetryingImage
