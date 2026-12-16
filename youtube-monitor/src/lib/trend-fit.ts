import type { MeasureEm } from './seat-text-fit'

/**
 * 下部バーの作業トレンドの寸法（px）。
 * width は、部屋の表示（人数・部屋の点・部屋名）が最も広くなる場合（3桁の人数、28部屋、
 * メンバー限定の部屋）でも、バーの余白と RoomStatus との間隔を
 * 残して収まる幅（ROOM_STATUS_TREND_GAP_PX は BottomBar.styles）。部屋の表示を広げるときは、これを狭める必要がないか確かめる。
 */
export const trendMetrics = {
	width: 728,
	iconWidth: 35,
	/** 絵と見出しの間隔 */
	iconGap: 10,
	labelSize: 20,
	/** 見出しと、ジャンル名・作業例の間隔 */
	labelGap: 22,
	genreSize: 27,
	countGap: 10,
	countSize: 21,
	/** ジャンル名の行と作業例の行の間隔 */
	rowGap: 5,
} as const

/** 作業例のチップの寸法（px）。幅は文字幅に左右の余白を足したもの。 */
export const chipMetrics = {
	height: 27,
	paddingX: 12,
	gap: 8,
	textSize: 17,
} as const

/** 計測と描画の端数の差で、チップがはみ出さないようにする余裕（px） */
const FIT_MARGIN_PX = 1

/**
 * 作業例の行（rowWidthPx）に、先頭から順に全体が入るチップの数。
 * 入らないチップが出た時点で止めるため、途中で切れたチップは出さない。
 * 先頭すら入らないときは 0（行を出さない）。ジャンル名や人数の長さには影響されない。
 */
export const countFittingChips = (
	examples: string[],
	rowWidthPx: number,
	measureEm: MeasureEm,
): number => {
	const { paddingX, gap, textSize } = chipMetrics
	let remaining = rowWidthPx - FIT_MARGIN_PX
	for (const [index, example] of examples.entries()) {
		remaining -=
			(index > 0 ? gap : 0) + measureEm(example) * textSize + paddingX * 2
		if (remaining < 0) {
			return index
		}
	}
	return examples.length
}
