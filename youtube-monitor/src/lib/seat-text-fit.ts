/**
 * 座席カードの文字の大きさを決める。文字幅は大きさに比例するため、
 * 1em あたりの幅を一度だけ測り、後は計算で決める。
 */

/** 文字列の幅を em で返す。 */
export type MeasureEm = (text: string) => number

/** 区切りの前後で改行してよいことをブラウザに伝える、幅のない文字 */
const BREAK_OPPORTUNITY = '​'

const startsWithJapanese =
	/^[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}ー]/u
const endsWithJapanese =
	/[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}ー]$/u
/** 前の語から切り離すと読みにくい、短い助詞や送り仮名、記号 */
const attachesToPrevious =
	/^(?:\p{Script=Hiragana}{1,2}|(?:(?![\p{Ps}\p{Pi}])[\p{P}\p{S}ー])+)$/u
const openingMark = /[\p{Ps}\p{Pi}]$/u
/** 英字や記号の後でも、前で改行してよい全角の開き括弧 */
const startsWithWideOpeningMark = /^(?![([{])[\p{Ps}\p{Pi}]/u
const trailingDigit = /\p{Nd}$/u

let wordSegmenter: Intl.Segmenter | undefined

/**
 * 改行してよい位置で文字列を分ける。つなげると元の文字列に戻る。
 * 日本語は語の切れ目、それ以外は空白の後だけで分ける。
 */
export const splitAtBreaks = (text: string): string[] => {
	wordSegmenter ??= new Intl.Segmenter('ja', { granularity: 'word' })
	const pieces: string[] = []
	for (const { segment } of wordSegmenter.segment(text)) {
		const previous = pieces.at(-1)
		const canBreak =
			previous !== undefined &&
			!/^\s/u.test(segment) &&
			(/\s$/u.test(previous) ||
				(startsWithWideOpeningMark.test(segment) &&
					!openingMark.test(previous)) ||
				((endsWithJapanese.test(previous) ||
					startsWithJapanese.test(segment)) &&
					!attachesToPrevious.test(segment) &&
					!openingMark.test(previous) &&
					!trailingDigit.test(previous)))
		if (previous === undefined || canBreak) {
			pieces.push(segment)
		} else {
			pieces[pieces.length - 1] = previous + segment
		}
	}
	return pieces
}

export const withBreakOpportunities = (text: string): string =>
	splitAtBreaks(text).join(BREAK_OPPORTUNITY)

/** 計測と実際の描画のわずかな差で折り返しが増えないようにする余裕 */
const WIDTH_MARGIN = 0.98

const countLines = (pieceWidths: number[], lineWidth: number): number => {
	let lines = 1
	let used = 0
	for (const width of pieceWidths) {
		if (width > lineWidth) {
			return Number.POSITIVE_INFINITY
		}
		if (used + width > lineWidth) {
			lines++
			used = 0
		}
		used += width
	}
	return lines
}

export type WorkNameSizes = {
	/** 1行で収まるときの最大 */
	oneLine: number
	/** 2行にするときの最大 */
	twoLines: number
	/** これ以上は縮めず、入らない分を「…」にする */
	min: number
}

/** 作業名を最大2行で収める大きさ（px）。ほぼ同じ大きさになるなら1行を選ぶ。 */
export const fitWorkNameSize = (
	text: string,
	lineWidthPx: number,
	{ oneLine, twoLines, min }: WorkNameSizes,
	measureEm: MeasureEm,
): number => {
	const available = lineWidthPx * WIDTH_MARGIN
	const oneLineSize = Math.min(
		oneLine,
		Math.floor(available / Math.max(measureEm(text), Number.EPSILON)),
	)
	if (oneLineSize >= twoLines - 1) {
		return oneLineSize
	}
	const pieceWidths = splitAtBreaks(text).map(measureEm)
	for (let size = twoLines; size > Math.max(min, oneLineSize); size--) {
		if (countLines(pieceWidths, available / size) <= 2) {
			return size
		}
	}
	return Math.max(min, oneLineSize)
}

/** sizePx の大きさで、作業名が2行に収まらず「…」で省略されるか。 */
export const isWorkNameTruncated = (
	text: string,
	lineWidthPx: number,
	sizePx: number,
	measureEm: MeasureEm,
): boolean =>
	countLines(
		splitAtBreaks(text).map(measureEm),
		(lineWidthPx * WIDTH_MARGIN) / sizePx,
	) > 2

/** 1行の文字を収める大きさ（px）。min より小さくはしない。 */
export const fitSingleLineSize = (
	text: string,
	lineWidthPx: number,
	max: number,
	min: number,
	measureEm: MeasureEm,
): number =>
	Math.max(
		min,
		Math.min(
			max,
			Math.floor(
				(lineWidthPx * WIDTH_MARGIN) /
					Math.max(measureEm(text), Number.EPSILON),
			),
		),
	)
