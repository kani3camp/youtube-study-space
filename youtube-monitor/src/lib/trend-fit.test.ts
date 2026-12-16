import { countFittingExamples, trendMetrics } from './trend-fit'

const measureEm = (text: string) => [...text].length

const countExamples = (examples: string[]) =>
	countFittingExamples({ label: '作業トレンド', examples }, measureEm)

// 見出しは 6字×20px=120px。幅 728px から、余裕 1px・見出し 120px・間隔 22px を除いた 585px が作業例の行。
const ROW_PX = 585

test('keeps every example that fits', () => {
	expect(countExamples(['英単語', 'リスニング', '韓国語'])).toBe(3)
})

test('drops whole examples from the first one that does not fit', () => {
	const tooLong = 'あ'.repeat(30)
	expect(countExamples(['英単語', tooLong, '韓国語'])).toBe(1)
})

test('keeps the first example, to be ellipsized, when not even it fits', () => {
	expect(countExamples(['あ'.repeat(40), '英単語'])).toBe(1)
	expect(countExamples([])).toBe(0)
})

test('leaves a small margin for the difference between measuring and drawing', () => {
	const secondOf = (px: number) => (text: string) =>
		text === '・B' ? px / trendMetrics.examplesSize : [...text].length
	const texts = { label: '作業トレンド', examples: ['A', 'B'] }
	// 先頭の例が 20px、残りは 565px。
	expect(countFittingExamples(texts, secondOf(ROW_PX - 20))).toBe(2)
	expect(countFittingExamples(texts, secondOf(ROW_PX - 20 + 1))).toBe(1)
})

test('a label narrower than its icon takes the width of the icon', () => {
	const measure = (text: string) =>
		text === 'B' ? 0 : text === '・B' ? 651 / 20 : 1
	// 見出しの文字は 1字=20px でアイコン（34px）より狭いため、行は 728-1-34-22=671px。
	expect(
		countFittingExamples({ label: 'A', examples: ['A', 'B'] }, measure),
	).toBe(2)
	const wider = (text: string) => (text === '・B' ? 652 / 20 : 1)
	expect(
		countFittingExamples({ label: 'A', examples: ['A', 'B'] }, wider),
	).toBe(1)
})

test.each([
	['narrow characters', 0.5],
	['full-width characters', 1],
	['wide characters', 1.1],
])('never lets whole examples run past the board with %s', (_, em) => {
	const label = '作業トレンド'
	const measure = (text: string) => [...text].length * em
	for (const length of [1, 3, 8, 15, 22, 29, 40]) {
		const examples = [
			'あ',
			'い'.repeat(length),
			'う'.repeat(length),
			'え'.repeat(5),
		]
		const count = countFittingExamples({ label, examples }, measure)
		const shown = examples.slice(0, count)
		const rowPx = measure(shown.join('・')) * trendMetrics.examplesSize
		const labelPx = Math.max(
			trendMetrics.iconWidth,
			measure(label) * trendMetrics.labelSize,
		)
		// 先頭の例だけは、入らなくても「…」で省略して出す。
		if (count > 1 || length < 29) {
			expect(labelPx + trendMetrics.labelGap + rowPx).toBeLessThanOrEqual(
				trendMetrics.width,
			)
		}
		expect(count).toBeGreaterThanOrEqual(1)
	}
})
