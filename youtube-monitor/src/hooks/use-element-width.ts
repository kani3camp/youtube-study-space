import { type RefObject, useLayoutEffect, useState } from 'react'

/**
 * 要素の実際の幅（px）。描画前と、計測できない環境（サーバーでの描画など）では 0。
 * レイアウトの都合で幅が変わっても、その幅に合わせて文字の量を決められる。
 */
export const useElementWidth = (ref: RefObject<HTMLElement | null>): number => {
	const [width, setWidth] = useState(0)

	useLayoutEffect(() => {
		const element = ref.current
		if (!element) {
			return
		}
		const measure = () => setWidth(element.getBoundingClientRect().width)
		measure()
		if (typeof ResizeObserver === 'undefined') {
			return
		}
		const observer = new ResizeObserver(measure)
		observer.observe(element)
		return () => observer.disconnect()
	}, [ref])

	return width
}
