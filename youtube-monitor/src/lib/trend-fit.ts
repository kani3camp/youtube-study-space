import type { MeasureEm } from './seat-text-fit'

/** 下部バーの作業トレンドの寸法（px） */
export const trendMetrics = {
	width: 702,
	iconWidth: 34,
	iconGap: 9,
	labelSize: 20,
	labelGap: 22,
	genreSize: 26,
	countGap: 9,
	countSize: 22,
	examplesGap: 20,
	examplesSize: 20,
} as const

export const TREND_EXAMPLE_SEPARATOR = '・'

/** 計測と描画の端数の差で、ジャンル名が「…」にならないようにする余裕（px） */
const FIT_MARGIN_PX = 1

type TrendTexts = {
	label: string
	genre: string
	count: string
	examples: string[]
}

/**
 * 途中で切れずに表示できる作業例の数。先頭から順に数え、
 * 入らない例があればそこで止める。ジャンル名だけは太い文字で測る。
 */
export const countFittingExamples = (
	{ label, genre, count, examples }: TrendTexts,
	measureEm: MeasureEm,
	measureGenreEm: MeasureEm = measureEm,
): number => {
	const m = trendMetrics
	let remaining =
		m.width -
		FIT_MARGIN_PX -
		(m.iconWidth + m.iconGap + measureEm(label) * m.labelSize + m.labelGap) -
		measureGenreEm(genre) * m.genreSize -
		(m.countGap + measureEm(count) * m.countSize) -
		m.examplesGap
	for (const [index, example] of examples.entries()) {
		remaining -=
			measureEm((index > 0 ? TREND_EXAMPLE_SEPARATOR : '') + example) *
			m.examplesSize
		if (remaining < 0) {
			return index
		}
	}
	return examples.length
}
