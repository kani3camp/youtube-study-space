import type { Point } from './overlay-map'

export type AxisAlignedBounds = {
	left: number
	top: number
	right: number
	bottom: number
}

export type Rational = {
	numerator: bigint
	denominator: bigint
}

export type ExactPoint = {
	x: Rational
	y: Rational
}

export type ExactBounds = {
	left: Rational
	top: Rational
	right: Rational
	bottom: Rational
}

type BoundsEdge = keyof ExactBounds

function greatestCommonDivisor(first: bigint, second: bigint): bigint {
	let a = first < 0n ? -first : first
	let b = second < 0n ? -second : second
	while (b !== 0n) {
		const remainder = a % b
		a = b
		b = remainder
	}
	return a
}

/** Keep every intermediate coordinate exact; denominators are always positive. */
export function rational(numerator: bigint, denominator = 1n): Rational {
	if (denominator === 0n) {
		throw new Error('A rational denominator must not be zero')
	}
	if (numerator === 0n) {
		return { numerator: 0n, denominator: 1n }
	}
	const sign = denominator < 0n ? -1n : 1n
	const divisor = greatestCommonDivisor(numerator, denominator)
	return {
		numerator: (sign * numerator) / divisor,
		denominator: (sign * denominator) / divisor,
	}
}

/** Convert a finite number from its shortest decimal form so decimal inputs stay exact. */
export function rationalFromNumber(value: number): Rational {
	if (!Number.isFinite(value)) {
		throw new Error(`A coordinate must be finite: ${value}`)
	}
	if (Number.isSafeInteger(value)) {
		return rational(BigInt(value))
	}

	const text = String(value)
	const match = /^(-?)(\d+)(?:\.(\d+))?(?:[eE]([+-]?\d+))?$/.exec(text)
	if (!match) {
		throw new Error(`Unsupported finite number format: ${text}`)
	}
	const [, sign, integerPart, fractionPart = '', exponentPart] = match
	const unsignedDigits = BigInt(`${integerPart}${fractionPart}`)
	const signedDigits = sign === '-' ? -unsignedDigits : unsignedDigits
	const exponent =
		(exponentPart ? Number.parseInt(exponentPart, 10) : 0) - fractionPart.length
	if (exponent >= 0) {
		return rational(signedDigits * 10n ** BigInt(exponent))
	}
	return rational(signedDigits, 10n ** BigInt(-exponent))
}

export function rationalToNumber(value: Rational): number {
	const asNumber = Number(value.numerator) / Number(value.denominator)
	if (Number.isFinite(asNumber)) {
		return asNumber
	}
	const scale = 10n ** 18n
	return Number((value.numerator * scale) / value.denominator) / 1e18
}

export function addRational(first: Rational, second: Rational): Rational {
	return rational(
		first.numerator * second.denominator + second.numerator * first.denominator,
		first.denominator * second.denominator,
	)
}

export function subtractRational(first: Rational, second: Rational): Rational {
	return rational(
		first.numerator * second.denominator - second.numerator * first.denominator,
		first.denominator * second.denominator,
	)
}

export function multiplyRational(first: Rational, second: Rational): Rational {
	return rational(
		first.numerator * second.numerator,
		first.denominator * second.denominator,
	)
}

function divideRational(first: Rational, second: Rational): Rational {
	return rational(
		first.numerator * second.denominator,
		first.denominator * second.numerator,
	)
}

export function compareRational(first: Rational, second: Rational): number {
	const left = first.numerator * second.denominator
	const right = second.numerator * first.denominator
	return left < right ? -1 : left > right ? 1 : 0
}

export function exactBoundsFromBounds(bounds: AxisAlignedBounds): ExactBounds {
	return {
		left: rationalFromNumber(bounds.left),
		top: rationalFromNumber(bounds.top),
		right: rationalFromNumber(bounds.right),
		bottom: rationalFromNumber(bounds.bottom),
	}
}

export function exactBoundsOverlap(
	first: ExactBounds,
	second: ExactBounds,
): boolean {
	return (
		compareRational(first.left, second.right) < 0 &&
		compareRational(first.right, second.left) > 0 &&
		compareRational(first.top, second.bottom) < 0 &&
		compareRational(first.bottom, second.top) > 0
	)
}

function pointInsideBoundsEdge(
	point: ExactPoint,
	bounds: ExactBounds,
	edge: BoundsEdge,
): boolean {
	switch (edge) {
		case 'left':
			return compareRational(point.x, bounds.left) >= 0
		case 'right':
			return compareRational(point.x, bounds.right) <= 0
		case 'top':
			return compareRational(point.y, bounds.top) >= 0
		case 'bottom':
			return compareRational(point.y, bounds.bottom) <= 0
	}
}

function boundsEdgeIntersection(
	start: ExactPoint,
	end: ExactPoint,
	bounds: ExactBounds,
	edge: BoundsEdge,
): ExactPoint {
	if (edge === 'left' || edge === 'right') {
		const x = bounds[edge]
		const ratio = divideRational(
			subtractRational(x, start.x),
			subtractRational(end.x, start.x),
		)
		return {
			x,
			y: addRational(
				start.y,
				multiplyRational(ratio, subtractRational(end.y, start.y)),
			),
		}
	}
	const y = bounds[edge]
	const ratio = divideRational(
		subtractRational(y, start.y),
		subtractRational(end.y, start.y),
	)
	return {
		x: addRational(
			start.x,
			multiplyRational(ratio, subtractRational(end.x, start.x)),
		),
		y,
	}
}

/** Clip one simple polygon by one half-plane, including either winding order. */
function clipPolygonToBoundsEdge(
	polygon: ExactPoint[],
	bounds: ExactBounds,
	edge: BoundsEdge,
): ExactPoint[] {
	if (polygon.length === 0) {
		return []
	}
	const clipped: ExactPoint[] = []
	let previous = polygon[polygon.length - 1]
	let previousInside = pointInsideBoundsEdge(previous, bounds, edge)
	for (const current of polygon) {
		const currentInside = pointInsideBoundsEdge(current, bounds, edge)
		if (currentInside) {
			if (!previousInside) {
				clipped.push(boundsEdgeIntersection(previous, current, bounds, edge))
			}
			clipped.push(current)
		} else if (previousInside) {
			clipped.push(boundsEdgeIntersection(previous, current, bounds, edge))
		}
		previous = current
		previousInside = currentInside
	}
	return clipped
}

function clipPolygonToBounds(
	polygon: ExactPoint[],
	bounds: ExactBounds,
): ExactPoint[] {
	let clipped = polygon
	for (const edge of ['left', 'right', 'top', 'bottom'] as const) {
		clipped = clipPolygonToBoundsEdge(clipped, bounds, edge)
		if (clipped.length === 0) {
			break
		}
	}
	return clipped
}

function polygonArea(polygon: ExactPoint[]): Rational {
	const doubledArea = polygon.reduce(
		(area, point, index) =>
			addRational(
				area,
				subtractRational(
					multiplyRational(point.x, polygon[(index + 1) % polygon.length].y),
					multiplyRational(polygon[(index + 1) % polygon.length].x, point.y),
				),
			),
		rational(0n),
	)
	const numerator =
		doubledArea.numerator < 0n ? -doubledArea.numerator : doubledArea.numerator
	return rational(numerator, doubledArea.denominator * 2n)
}

function exactIntersectionArea(
	polygon: ExactPoint[],
	bounds: ExactBounds,
): Rational {
	return polygonArea(clipPolygonToBounds(polygon, bounds))
}

function toExactPolygon(polygon: Point[]): ExactPoint[] {
	return polygon.map((point) => ({
		x: rationalFromNumber(point.x),
		y: rationalFromNumber(point.y),
	}))
}

/** Exact zero-area contact is disjoint; every positive-area overlap counts. */
export function exactPolygonOverlapsBounds(
	polygon: ExactPoint[],
	bounds: ExactBounds,
): boolean {
	return exactIntersectionArea(polygon, bounds).numerator > 0n
}

/** Full containment is exact area equality, with no absolute area threshold. */
export function exactPolygonContainsBounds(
	polygon: ExactPoint[],
	bounds: ExactBounds,
): boolean {
	const boundsArea = multiplyRational(
		subtractRational(bounds.right, bounds.left),
		subtractRational(bounds.bottom, bounds.top),
	)
	return (
		compareRational(exactIntersectionArea(polygon, bounds), boundsArea) >= 0
	)
}

/** Exact zero-area contact is disjoint; every positive-area overlap counts. */
export function polygonOverlapsBounds(
	polygon: Point[],
	bounds: AxisAlignedBounds,
): boolean {
	return exactPolygonOverlapsBounds(
		toExactPolygon(polygon),
		exactBoundsFromBounds(bounds),
	)
}

/** Full containment is exact area equality, with no absolute area threshold. */
export function polygonContainsBounds(
	polygon: Point[],
	bounds: AxisAlignedBounds,
): boolean {
	return exactPolygonContainsBounds(
		toExactPolygon(polygon),
		exactBoundsFromBounds(bounds),
	)
}
