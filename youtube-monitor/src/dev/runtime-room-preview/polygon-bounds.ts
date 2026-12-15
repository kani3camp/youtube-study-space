import type { Point } from './overlay-map'

type AxisAlignedBounds = {
	left: number
	top: number
	right: number
	bottom: number
}

type Rational = {
	numerator: bigint
	denominator: bigint
}

type ExactPoint = {
	x: Rational
	y: Rational
}

type ExactBounds = {
	left: Rational
	top: Rational
	right: Rational
	bottom: Rational
}

type BoundsEdge = keyof ExactBounds

const numberBuffer = new ArrayBuffer(8)
const numberAsFloat = new Float64Array(numberBuffer)
const numberAsBits = new BigUint64Array(numberBuffer)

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
function rational(numerator: bigint, denominator = 1n): Rational {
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

/** Convert the exact IEEE-754 value, not its rounded decimal display. */
function fromNumber(value: number): Rational {
	if (!Number.isFinite(value)) {
		throw new Error(`A coordinate must be finite: ${value}`)
	}
	if (Number.isSafeInteger(value)) {
		return rational(BigInt(value))
	}

	numberAsFloat[0] = value
	const bits = numberAsBits[0]
	const negative = bits >> 63n === 1n
	const exponentBits = (bits >> 52n) & 0x7ffn
	const fraction = bits & 0xfffffffffffffn
	const mantissa = exponentBits === 0n ? fraction : fraction | (1n << 52n)
	const exponent =
		exponentBits === 0n ? -1074 : Number(exponentBits) - 1023 - 52
	const signedMantissa = negative ? -mantissa : mantissa
	return exponent >= 0
		? rational(signedMantissa << BigInt(exponent))
		: rational(signedMantissa, 1n << BigInt(-exponent))
}

function add(first: Rational, second: Rational): Rational {
	return rational(
		first.numerator * second.denominator + second.numerator * first.denominator,
		first.denominator * second.denominator,
	)
}

function subtract(first: Rational, second: Rational): Rational {
	return rational(
		first.numerator * second.denominator - second.numerator * first.denominator,
		first.denominator * second.denominator,
	)
}

function multiply(first: Rational, second: Rational): Rational {
	return rational(
		first.numerator * second.numerator,
		first.denominator * second.denominator,
	)
}

function divide(first: Rational, second: Rational): Rational {
	return rational(
		first.numerator * second.denominator,
		first.denominator * second.numerator,
	)
}

function compare(first: Rational, second: Rational): number {
	const left = first.numerator * second.denominator
	const right = second.numerator * first.denominator
	return left < right ? -1 : left > right ? 1 : 0
}

function pointInsideBoundsEdge(
	point: ExactPoint,
	bounds: ExactBounds,
	edge: BoundsEdge,
): boolean {
	switch (edge) {
		case 'left':
			return compare(point.x, bounds.left) >= 0
		case 'right':
			return compare(point.x, bounds.right) <= 0
		case 'top':
			return compare(point.y, bounds.top) >= 0
		case 'bottom':
			return compare(point.y, bounds.bottom) <= 0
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
		const ratio = divide(subtract(x, start.x), subtract(end.x, start.x))
		return { x, y: add(start.y, multiply(ratio, subtract(end.y, start.y))) }
	}
	const y = bounds[edge]
	const ratio = divide(subtract(y, start.y), subtract(end.y, start.y))
	return { x: add(start.x, multiply(ratio, subtract(end.x, start.x))), y }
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
			add(
				area,
				subtract(
					multiply(point.x, polygon[(index + 1) % polygon.length].y),
					multiply(polygon[(index + 1) % polygon.length].x, point.y),
				),
			),
		rational(0n),
	)
	const numerator =
		doubledArea.numerator < 0n ? -doubledArea.numerator : doubledArea.numerator
	return rational(numerator, doubledArea.denominator * 2n)
}

function toExactGeometry(polygon: Point[], bounds: AxisAlignedBounds) {
	return {
		polygon: polygon.map((point) => ({
			x: fromNumber(point.x),
			y: fromNumber(point.y),
		})),
		bounds: {
			left: fromNumber(bounds.left),
			top: fromNumber(bounds.top),
			right: fromNumber(bounds.right),
			bottom: fromNumber(bounds.bottom),
		},
	}
}

function intersectionArea(
	polygon: Point[],
	bounds: AxisAlignedBounds,
): Rational {
	const exact = toExactGeometry(polygon, bounds)
	return polygonArea(clipPolygonToBounds(exact.polygon, exact.bounds))
}

/** Exact zero-area contact is disjoint; every positive-area overlap counts. */
export function polygonOverlapsBounds(
	polygon: Point[],
	bounds: AxisAlignedBounds,
): boolean {
	return intersectionArea(polygon, bounds).numerator > 0n
}

/** Full containment is exact area equality, with no absolute area threshold. */
export function polygonContainsBounds(
	polygon: Point[],
	bounds: AxisAlignedBounds,
): boolean {
	const boundsArea = multiply(
		subtract(fromNumber(bounds.right), fromNumber(bounds.left)),
		subtract(fromNumber(bounds.bottom), fromNumber(bounds.top)),
	)
	return compare(intersectionArea(polygon, bounds), boundsArea) >= 0
}
