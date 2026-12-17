type CubicBezier = readonly [x1: number, y1: number, x2: number, y2: number]

const bezierAt = (p1: number, p2: number, t: number): number =>
	3 * (1 - t) ** 2 * t * p1 + 3 * (1 - t) * t ** 2 * p2 + t ** 3

const easedProgress = (
	[x1, y1, x2, y2]: CubicBezier,
	progress: number,
): number => {
	let low = 0
	let high = 1
	for (let i = 0; i < 30; i++) {
		const middle = (low + high) / 2
		if (bezierAt(x1, x2, middle) < progress) {
			low = middle
		} else {
			high = middle
		}
	}
	return bezierAt(y1, y2, (low + high) / 2)
}

/**
 * cubic-bezier と同じ曲線を、階段状に進める CSS のイージング。
 * 値が変わらない間は画面が描き直されないため、ゆっくりした変化の描き直しの回数を減らせる。
 */
export const steppedEasing = (curve: CubicBezier, steps: number): string => {
	const percent = (step: number) => `${((100 * step) / steps).toFixed(2)}%`
	const stops = Array.from({ length: steps }, (_, step) => {
		const value =
			step === steps - 1 ? 1 : easedProgress(curve, (step + 1) / steps)
		return `${value.toFixed(4)} ${percent(step)} ${percent(step + 1)}`
	})
	return `linear(${stops.join(', ')})`
}
