import { countFittingExamples } from './trend-fit'

const measureEm = (text: string) => [...text].length

const countExamples = (genre: string, examples: string[]) =>
	countFittingExamples(
		{ label: '作業トレンド', genre, count: '9人', examples },
		measureEm,
	)

test('keeps every example that fits', () => {
	expect(countExamples('語学', ['英単語', 'リスニング', '韓国語'])).toBe(3)
})

test('drops whole examples from the first one that does not fit', () => {
	const tooLong = 'あ'.repeat(30)
	expect(countExamples('語学', ['英単語', tooLong, '韓国語'])).toBe(1)
	expect(countExamples('語学', [tooLong, '韓国語'])).toBe(0)
})

test('leaves a small margin for the difference between measuring and drawing', () => {
	// 見出し・ジャンル名・人数などで 310px を使い、残りは 392px。
	const exactly = (px: number) => ({
		label: '作業トレンド',
		genre: '語学',
		count: '9人',
		examples: [`${px}`],
	})
	const measure = (px: number) => (text: string) =>
		text === `${px}` ? px / 20 : [...text].length
	expect(countFittingExamples(exactly(391), measure(391))).toBe(1)
	expect(countFittingExamples(exactly(392), measure(392))).toBe(0)
})

test('measures the genre with its own weight', () => {
	// 作業例は 390px で、残りの 391px に収まる。
	const texts = {
		label: '作業トレンド',
		genre: '語学',
		count: '9人',
		examples: ['例'],
	}
	const measureEm = (text: string) => (text === '例' ? 19.5 : [...text].length)
	expect(countFittingExamples(texts, measureEm)).toBe(1)
	// ジャンル名を太い文字で測ると 1.56px 広くなり、作業例は収まらない。
	const measureGenreEm = (text: string) => [...text].length * 1.03
	expect(countFittingExamples(texts, measureEm, measureGenreEm)).toBe(0)
})

test('shows no examples when the genre already fills the width', () => {
	expect(countExamples('あ'.repeat(40), ['英単語'])).toBe(0)
	expect(countExamples('語学', [])).toBe(0)
})
