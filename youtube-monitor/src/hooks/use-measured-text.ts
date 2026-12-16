import { useCallback, useEffect, useState } from 'react'
import { fontFamily } from '../lib/fonts'
import type { MeasureEm } from '../lib/seat-text-fit'

const MEASURE_FONT_SIZE_PX = 100

/** 計測できない環境（サーバーでの描画など）では、全角の幅で見積もる。 */
const estimateEm: MeasureEm = (text) => [...text].length

/** 画面では、続いた半角の空白や改行が1つの空白にまとまるため、測る前に同じ形にそろえる。 */
const collapseSpaces = (text: string): string =>
	text.replace(/[ \t\r\n\f]+/g, ' ')

let context: CanvasRenderingContext2D | null | undefined

const createMeasureEm =
	(fontWeight: number): MeasureEm =>
	(text) => {
		context ??= document.createElement('canvas').getContext('2d')
		if (!context) {
			return estimateEm(text)
		}
		context.font = `${fontWeight} ${MEASURE_FONT_SIZE_PX}px ${fontFamily}`
		return (
			context.measureText(collapseSpaces(text)).width / MEASURE_FONT_SIZE_PX
		)
	}

/** Test helper: 描画の検証ごとに canvas の差し替えを反映する。 */
export const resetMeasureContextForTest = (): void => {
	context = undefined
}

/** 太さを指定して文字幅を測る関数を返す。 */
export type MeasureEmAt = (fontWeight: number) => MeasureEm

const measureEmAt: MeasureEmAt = createMeasureEm
const estimateEmAt: MeasureEmAt = () => estimateEm

/**
 * computeSize の結果を返す。日本語のフォントは使う文字の分だけ後から読み込まれるため、
 * 読み込みが終わるたびに測り直す。computeSize は useCallback で固定して渡す。
 * 太さの違う文字を並べて測るときに使う。
 */
export const useMeasuredTextAt = (
	computeSize: (measureAt: MeasureEmAt) => number,
): number => {
	const [measured, setMeasured] = useState<{
		computeSize: typeof computeSize
		value: number
	} | null>(null)

	useEffect(() => {
		const measure = () => {
			const value = computeSize(measureEmAt)
			setMeasured((current) =>
				current?.computeSize === computeSize && current.value === value
					? current
					: { computeSize, value },
			)
		}
		measure()

		const { fonts } = document
		if (fonts === undefined) {
			return
		}
		fonts.addEventListener('loadingdone', measure)
		return () => fonts.removeEventListener('loadingdone', measure)
	}, [computeSize])

	return measured?.computeSize === computeSize
		? measured.value
		: computeSize(estimateEmAt)
}

/** fontWeight の太さで測った computeSize の結果を返す。 */
export const useMeasuredText = (
	fontWeight: number,
	computeSize: (measureEm: MeasureEm) => number,
): number =>
	useMeasuredTextAt(
		useCallback(
			(measureAt: MeasureEmAt) => computeSize(measureAt(fontWeight)),
			[fontWeight, computeSize],
		),
	)
