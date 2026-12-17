import {
	fitSingleLineSize,
	fitWorkNameSize,
	isWorkNameTruncated,
	type MeasureEm,
	splitAtBreaks,
} from './seat-text-fit'

/** 全角は 1em、半角は 0.6em とみなす。 */
const measureEm: MeasureEm = (text) =>
	[...text].reduce(
		(width, char) => width + (/[\x20-\x7e]/.test(char) ? 0.6 : 1),
		0,
	)

const general = { oneLine: 27, twoLines: 22, min: 18 }
const fitGeneral = (text: string) =>
	fitWorkNameSize(text, 130, general, measureEm)

describe('splitAtBreaks', () => {
	test.each([
		['プレゼン資料作成', ['プレゼン', '資料', '作成']],
		['試験の午後問題', ['試験の', '午後', '問題']],
		['TOEICリスニング', ['TOEIC', 'リスニング']],
		['TOEIC𠮷野', ['TOEIC', '𠮷', '野']],
		['簿記2級', ['簿記', '2級']],
		['「数学」の復習', ['「数学」の', '復習']],
		['英語（リスニング）', ['英語', '（リスニング）']],
		['過去問【午前】', ['過去', '問', '【午前】']],
		['Python（基礎）', ['Python', '（基礎）']],
		['「英語」（復習）', ['「英語」', '（復習）']],
		['f(x)の微分', ['f(x)の', '微分']],
		['Reading "The Great Gatsby"', ['Reading ', '"The ', 'Great ', 'Gatsby"']],
		['영어 단어 공부', ['영어 ', '단어 ', '공부']],
	])('%s', (text, expected) => {
		expect(splitAtBreaks(text)).toEqual(expected)
	})

	test.each(['', '👋おかえり  なさいませ👋', 'a-b_c/d', 'ー〜…'])(
		'does not lose characters: %s',
		(text) => {
			expect(splitAtBreaks(text).join('')).toBe(text)
		},
	)
})

describe('isWorkNameTruncated', () => {
	test.each([
		['typing', false],
		['プレゼン資料作成', false],
		['データベーススペシャリスト試験の午後問題', true],
	])('%s: %s', (text, expected) => {
		expect(isWorkNameTruncated(text, 130, fitGeneral(text), measureEm)).toBe(
			expected,
		)
	})
})

describe('fitWorkNameSize', () => {
	test('keeps the largest size for a short name', () => {
		expect(fitGeneral('英単語')).toBe(27)
	})

	test('prefers one line when the size is close to the two-line size', () => {
		expect(fitGeneral('コーディング')).toBe(21)
	})

	test('uses two lines when one line would be much smaller', () => {
		expect(fitGeneral('プレゼン資料作成')).toBe(22)
	})

	test('shrinks so that a long word is not broken', () => {
		expect(fitGeneral('データベースの設計')).toBe(18)
	})

	test.each([
		'データベーススペシャリスト試験の午後問題',
		'ABCDEFGHIJKLMNOPQRSTUVWXYZABCDEFGHIJKLMNOPQRSTUVWXYZ',
	])('never goes below the minimum: %s', (text) => {
		expect(fitGeneral(text)).toBe(18)
	})
})

test('fitSingleLineSize stays between the limits', () => {
	expect(fitSingleLineSize('ことり', 130, 23, 18, measureEm)).toBe(23)
	expect(fitSingleLineSize('ながいなま', 100, 23, 18, measureEm)).toBe(19)
	expect(
		fitSingleLineSize('ながいなまえのひとです', 130, 23, 18, measureEm),
	).toBe(18)
})
