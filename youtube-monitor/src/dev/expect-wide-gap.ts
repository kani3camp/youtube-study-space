/** コマンドと引数が横に並び、文字の大きさの半分だけ空いていることを確かめる。 */
export const expectWideGap = (element: HTMLElement | null): void => {
	if (!element) {
		throw new Error('コマンドと引数を囲む要素がありません')
	}
	const { display, columnGap, fontSize } = getComputedStyle(element)
	// 親も flex のときは、inline-flex が flex に変わる。
	expect(display).toMatch(/^(inline-)?flex$/)
	expect(Number.parseFloat(columnGap)).toBeCloseTo(
		Number.parseFloat(fontSize) * 0.5,
	)
}
