import { chipMetrics, countFittingChips } from './trend-fit'

/** 全角1字=1em。チップの幅は 17px×字数 + 左右の余白 24px。 */
const measureEm = (text: string) => [...text].length

const chipWidth = (length: number) =>
	length * chipMetrics.textSize + chipMetrics.paddingX * 2

test('keeps every chip that fits', () => {
	const row = chipWidth(3) + chipMetrics.gap + chipWidth(5) + 1
	expect(countFittingChips(['英単語', 'リスニング'], row, measureEm)).toBe(2)
})

test('keeps only the leading chips that fit whole', () => {
	const row = chipWidth(3) + chipMetrics.gap + chipWidth(5) + 1
	expect(
		countFittingChips(['英単語', 'リスニング', '韓国語'], row, measureEm),
	).toBe(2)
	// 後ろの短いチップが入る余白があっても、入らない手前のチップを飛ばして出さない。
	const first = chipWidth(3) + 1
	expect(
		countFittingChips(
			['英単語', 'あ'.repeat(30), 'あ'],
			first + 200,
			measureEm,
		),
	).toBe(1)
})

test('shows no chip when even the first one does not fit', () => {
	expect(countFittingChips(['あ'.repeat(40), '英単語'], 500, measureEm)).toBe(0)
	expect(countFittingChips(['英単語'], chipWidth(3), measureEm)).toBe(0)
	expect(countFittingChips([], 500, measureEm)).toBe(0)
})

test('leaves a small margin for the difference between measuring and drawing', () => {
	const exact = chipWidth(3) + chipMetrics.gap + chipWidth(3)
	expect(countFittingChips(['英単語', '韓国語'], exact + 1, measureEm)).toBe(2)
	expect(countFittingChips(['英単語', '韓国語'], exact + 0.5, measureEm)).toBe(
		1,
	)
})

test('the number of chips depends only on the row width and the examples', () => {
	const examples = ['数学の過去問', '英語長文の音読', '古文の復習']
	// 行の幅が同じなら、ジャンル名や人数の長さで変わらない。広くなれば増え、狭くなれば減る。
	const counts = [100, 140, 270, 300, 380, 560].map((row) =>
		countFittingChips(examples, row, measureEm),
	)
	expect(counts).toEqual([0, 1, 1, 2, 2, 3])
	expect(counts).toEqual([...counts].sort((a, b) => a - b))
})

test.each([
	['narrow characters', 0.5],
	['full-width characters', 1],
	['wide characters', 1.1],
])('never lets the shown chips run past the row with %s', (_, em) => {
	const measure = (text: string) => [...text].length * em
	for (const row of [60, 150, 300, 541, 700]) {
		for (const length of [1, 3, 8, 15, 22, 29]) {
			const examples = ['あ', 'い'.repeat(length), 'う'.repeat(length), 'え']
			const count = countFittingChips(examples, row, measure)
			const shown = examples.slice(0, count)
			const used =
				shown.reduce(
					(sum, example) =>
						sum + measure(example) * chipMetrics.textSize + chipWidth(0),
					0,
				) +
				Math.max(0, count - 1) * chipMetrics.gap
			expect(used).toBeLessThanOrEqual(row)
		}
	}
})
