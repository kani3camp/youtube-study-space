import type { MeasureEm } from './seat-text-fit'

/**
 * 下部バーの作業トレンドの寸法（px）。
 * width は、部屋の表示（人数・部屋の点・部屋名）が最も広くなる場合（3桁の人数、28部屋、
 * メンバー限定の部屋）でも、バーの余白と RoomStatus との間隔を
 * 残して収まる幅（ROOM_STATUS_TREND_GAP_PX は BottomBar.styles）。部屋の表示を広げるときは、これを狭める必要がないか確かめる。
 */
export const trendMetrics = {
	width: 728,
	iconWidth: 34,
	/** 見出しの絵と文字の縦の間隔 */
	iconGap: 6,
	labelSize: 20,
	/** 見出しと、ジャンル名・作業例の間隔 */
	labelGap: 22,
	genreSize: 26,
	countGap: 9,
	countSize: 22,
	/** ジャンル名の行と作業例の行の間隔 */
	rowGap: 4,
	examplesSize: 20,
} as const

export const TREND_EXAMPLE_SEPARATOR = '・'

/** 計測と描画の端数の差で、作業例が「…」にならないようにする余裕（px） */
const FIT_MARGIN_PX = 1

type TrendTexts = {
	label: string
	examples: string[]
}

/**
 * 作業例の行に表示する作業例の数。先頭から順に数え、入らない例があればそこで止める。
 * 先頭の例すら入らないときも、先頭の例を1つ出し、入らない分は「…」で省略する。
 * ジャンル名と人数は別の行なので、作業例の幅には影響しない。
 */
export const countFittingExamples = (
	{ label, examples }: TrendTexts,
	measureEm: MeasureEm,
): number => {
	const m = trendMetrics
	let remaining =
		m.width -
		FIT_MARGIN_PX -
		Math.max(m.iconWidth, measureEm(label) * m.labelSize) -
		m.labelGap
	for (const [index, example] of examples.entries()) {
		remaining -=
			measureEm((index > 0 ? TREND_EXAMPLE_SEPARATOR : '') + example) *
			m.examplesSize
		if (remaining < 0) {
			return Math.max(index, 1)
		}
	}
	return examples.length
}
