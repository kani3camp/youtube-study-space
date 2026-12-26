/**
 * コマンドと引数が横に並び、文字の大きさの半分だけ空いていることを確かめる。
 * display は計算後の値。親も flex のときは、inline-flex が flex に変わる。
 */
export const expectWideGap = (
	element: HTMLElement | null,
	display: 'flex' | 'inline-flex',
): void => {
	if (!element) {
		throw new Error('コマンドと引数を囲む要素がありません')
	}
	const style = getComputedStyle(element)
	expect(style.display).toBe(display)
	expect(Number.parseFloat(style.columnGap)).toBeCloseTo(
		Number.parseFloat(style.fontSize) * 0.5,
	)
}
