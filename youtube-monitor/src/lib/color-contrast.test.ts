import {
	compositeColors,
	getContrastRatio,
	getRelativeLuminance,
	rgba,
} from './color-contrast'

describe('WCAG color utilities', () => {
	test('black/white の相対輝度とコントラスト比を計算する', () => {
		expect(getRelativeLuminance(rgba(0, 0, 0))).toBe(0)
		expect(getRelativeLuminance(rgba(255, 255, 255))).toBe(1)
		expect(getContrastRatio(rgba(0, 0, 0), rgba(255, 255, 255))).toBe(21)
	})

	test('半透明の前景色をsource-overで合成する', () => {
		expect(compositeColors(rgba(255, 255, 255, 0.5), rgba(0, 0, 0))).toEqual({
			r: 127.5,
			g: 127.5,
			b: 127.5,
			a: 1,
		})
	})
})
