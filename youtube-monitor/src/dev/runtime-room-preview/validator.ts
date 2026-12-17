import type {
	OverlayZone,
	RuntimeProfile,
	RuntimeRoomOverlayMap,
} from './overlay-map'
import { roomLayoutForProfile } from './overlay-map'
import {
	addRational,
	compareRational,
	type ExactBounds,
	type ExactPoint,
	exactBoundsFromBounds,
	exactBoundsOverlap,
	exactPolygonContainsBounds,
	exactPolygonOverlapsBounds,
	multiplyRational,
	type Rational,
	rational,
	rationalFromNumber,
	rationalToNumber,
	subtractRational,
} from './polygon-bounds'

const ZERO = rational(0n)
const HALF = rational(1n, 2n)
const NEGATIVE_HALF = rational(-1n, 2n)
const ONE = rational(1n)
const NEGATIVE_ONE = rational(-1n)
const HALF_SQRT_3 = rationalFromNumber(Math.sin(Math.PI / 3))
const NEGATIVE_HALF_SQRT_3 = rational(
	-HALF_SQRT_3.numerator,
	HALF_SQRT_3.denominator,
)

export type Bounds = {
	left: number
	top: number
	right: number
	bottom: number
}

export type SeatBounds = Bounds & {
	seatId: number
}

export type SeatCollision = {
	seatIds: [number, number]
}

export type ZoneIntrusion = {
	seatId: number
	zoneId: string
}

export type SeatZoneAssignmentError = {
	seatId: number
	zoneId: string | null
	reason: 'missing' | 'empty-zone-id' | 'unknown-zone' | 'duplicate-zone-id'
}

export type RuntimeRoomValidation = {
	profile: RuntimeProfile
	seatBounds: SeatBounds[]
	seatCollisions: SeatCollision[]
	overflows: number[]
	protectedVisualZoneIntrusions: ZoneIntrusion[]
	mainCirculationIntrusions: ZoneIntrusion[]
	seatZoneMisses: ZoneIntrusion[]
	seatZoneAssignmentErrors: SeatZoneAssignmentError[]
	isValid: boolean
}

function exactRotationCosSin(rotate: number): {
	cosine: Rational
	sine: Rational
} {
	if (!Number.isFinite(rotate)) {
		throw new Error(`A rotation angle must be finite: ${rotate}`)
	}
	const signedMod = rotate % 360
	if (Number.isInteger(rotate)) {
		const normalized = signedMod < 0 ? signedMod + 360 : signedMod
		switch (normalized) {
			case 0:
				return { cosine: ONE, sine: ZERO }
			case 30:
				return { cosine: HALF_SQRT_3, sine: HALF }
			case 60:
				return { cosine: HALF, sine: HALF_SQRT_3 }
			case 90:
				return { cosine: ZERO, sine: ONE }
			case 120:
				return { cosine: NEGATIVE_HALF, sine: HALF_SQRT_3 }
			case 150:
				return { cosine: NEGATIVE_HALF_SQRT_3, sine: HALF }
			case 180:
				return { cosine: NEGATIVE_ONE, sine: ZERO }
			case 210:
				return { cosine: NEGATIVE_HALF_SQRT_3, sine: NEGATIVE_HALF }
			case 240:
				return { cosine: NEGATIVE_HALF, sine: NEGATIVE_HALF_SQRT_3 }
			case 270:
				return { cosine: ZERO, sine: NEGATIVE_ONE }
			case 300:
				return { cosine: HALF, sine: NEGATIVE_HALF_SQRT_3 }
			case 330:
				return { cosine: HALF_SQRT_3, sine: NEGATIVE_HALF }
		}
	}
	const radians = (signedMod * Math.PI) / 180
	return {
		cosine: rationalFromNumber(Math.cos(radians)),
		sine: rationalFromNumber(Math.sin(radians)),
	}
}

function minRational(values: Rational[]): Rational {
	return values.reduce((current, candidate) =>
		compareRational(candidate, current) < 0 ? candidate : current,
	)
}

function maxRational(values: Rational[]): Rational {
	return values.reduce((current, candidate) =>
		compareRational(candidate, current) > 0 ? candidate : current,
	)
}

function rotatedRectExactBounds({
	x,
	y,
	width,
	height,
	rotate,
}: {
	x: number
	y: number
	width: number
	height: number
	rotate: number
}): ExactBounds {
	const originX = rationalFromNumber(x)
	const originY = rationalFromNumber(y)
	const rectWidth = rationalFromNumber(width)
	const rectHeight = rationalFromNumber(height)
	const { cosine, sine } = exactRotationCosSin(rotate)
	const corners = [
		{ x: ZERO, y: ZERO },
		{ x: rectWidth, y: ZERO },
		{ x: ZERO, y: rectHeight },
		{ x: rectWidth, y: rectHeight },
	].map((corner) => ({
		x: addRational(
			originX,
			subtractRational(
				multiplyRational(corner.x, cosine),
				multiplyRational(corner.y, sine),
			),
		),
		y: addRational(
			originY,
			addRational(
				multiplyRational(corner.x, sine),
				multiplyRational(corner.y, cosine),
			),
		),
	}))

	return {
		left: minRational(corners.map((corner) => corner.x)),
		top: minRational(corners.map((corner) => corner.y)),
		right: maxRational(corners.map((corner) => corner.x)),
		bottom: maxRational(corners.map((corner) => corner.y)),
	}
}

export function rotatedRectBounds(rect: {
	x: number
	y: number
	width: number
	height: number
	rotate: number
}): Bounds {
	const exact = rotatedRectExactBounds(rect)
	return {
		left: rationalToNumber(exact.left),
		top: rationalToNumber(exact.top),
		right: rationalToNumber(exact.right),
		bottom: rationalToNumber(exact.bottom),
	}
}

/** Border contact is allowed; positive-area overlap is not. */
export function boundsOverlap(first: Bounds, second: Bounds): boolean {
	return exactBoundsOverlap(
		exactBoundsFromBounds(first),
		exactBoundsFromBounds(second),
	)
}

function exactZonePolygon(zone: OverlayZone): ExactPoint[] {
	if (zone.shape.type === 'polygon') {
		return zone.shape.points.map((point) => ({
			x: rationalFromNumber(point.x),
			y: rationalFromNumber(point.y),
		}))
	}
	const left = rationalFromNumber(zone.shape.x)
	const top = rationalFromNumber(zone.shape.y)
	const right = addRational(left, rationalFromNumber(zone.shape.width))
	const bottom = addRational(top, rationalFromNumber(zone.shape.height))
	return [
		{ x: left, y: top },
		{ x: right, y: top },
		{ x: right, y: bottom },
		{ x: left, y: bottom },
	]
}

export function boundsOverlapZone(bounds: Bounds, zone: OverlayZone): boolean {
	return exactPolygonOverlapsBounds(
		exactZonePolygon(zone),
		exactBoundsFromBounds(bounds),
	)
}

export function validateRuntimeRoom(
	overlayMap: RuntimeRoomOverlayMap,
	profile: RuntimeProfile,
): RuntimeRoomValidation {
	const layout = roomLayoutForProfile(overlayMap, profile)
	const exactSeatEntries = layout.seats.map((seat) => {
		const exactBounds = rotatedRectExactBounds({
			x: seat.x,
			y: seat.y,
			width: layout.seat_shape.width,
			height: layout.seat_shape.height,
			rotate: seat.rotate,
		})
		return {
			seatId: seat.id,
			exactBounds,
			bounds: {
				seatId: seat.id,
				left: rationalToNumber(exactBounds.left),
				top: rationalToNumber(exactBounds.top),
				right: rationalToNumber(exactBounds.right),
				bottom: rationalToNumber(exactBounds.bottom),
			},
		}
	})
	const seatBounds = exactSeatEntries.map((entry) => entry.bounds)
	const seatCollisions: SeatCollision[] = []
	for (let first = 0; first < exactSeatEntries.length; first++) {
		for (let second = first + 1; second < exactSeatEntries.length; second++) {
			if (
				exactBoundsOverlap(
					exactSeatEntries[first].exactBounds,
					exactSeatEntries[second].exactBounds,
				)
			) {
				seatCollisions.push({
					seatIds: [
						exactSeatEntries[first].seatId,
						exactSeatEntries[second].seatId,
					],
				})
			}
		}
	}

	const roomRight = rationalFromNumber(layout.room_shape.width)
	const roomBottom = rationalFromNumber(layout.room_shape.height)
	const overflows = exactSeatEntries
		.filter(
			({ exactBounds }) =>
				compareRational(exactBounds.left, ZERO) < 0 ||
				compareRational(exactBounds.top, ZERO) < 0 ||
				compareRational(exactBounds.right, roomRight) > 0 ||
				compareRational(exactBounds.bottom, roomBottom) > 0,
		)
		.map(({ seatId }) => seatId)
	const intrusions = (zones: OverlayZone[]): ZoneIntrusion[] => {
		const exactZones = zones.map((zone) => ({
			id: zone.id,
			polygon: exactZonePolygon(zone),
		}))
		return exactSeatEntries.flatMap(({ seatId, exactBounds }) =>
			exactZones
				.filter((zone) => exactPolygonOverlapsBounds(zone.polygon, exactBounds))
				.map((zone) => ({ seatId, zoneId: zone.id })),
		)
	}
	const protectedVisualZoneIntrusions = intrusions(
		overlayMap.runtime_preview.protected_visual_zones,
	)
	const mainCirculationIntrusions = intrusions(
		overlayMap.runtime_preview.main_circulation,
	)
	const seatZonesByTrimmedId = new Map<string, OverlayZone[]>()
	for (const candidate of overlayMap.runtime_preview.seat_zones) {
		const trimmedId = candidate.id.trim()
		if (trimmedId.length === 0) {
			continue
		}
		const existing = seatZonesByTrimmedId.get(trimmedId)
		if (existing) {
			existing.push(candidate)
		} else {
			seatZonesByTrimmedId.set(trimmedId, [candidate])
		}
	}
	const seatZoneAssignmentErrors: SeatZoneAssignmentError[] = []
	const seatZoneMisses = exactSeatEntries.flatMap(({ seatId, exactBounds }) => {
		const zoneId = overlayMap.runtime_preview.seat_zone_by_seat_id?.[seatId]
		if (zoneId === undefined) {
			seatZoneAssignmentErrors.push({
				seatId,
				zoneId: null,
				reason: 'missing',
			})
			return []
		}
		const trimmedZoneId = zoneId.trim()
		if (trimmedZoneId.length === 0) {
			seatZoneAssignmentErrors.push({
				seatId,
				zoneId,
				reason: 'empty-zone-id',
			})
			return []
		}
		const matchingZones = seatZonesByTrimmedId.get(trimmedZoneId) ?? []
		if (matchingZones.length > 1) {
			seatZoneAssignmentErrors.push({
				seatId,
				zoneId,
				reason: 'duplicate-zone-id',
			})
			return []
		}
		const zone = matchingZones.find((candidate) => candidate.id === zoneId)
		if (!zone) {
			seatZoneAssignmentErrors.push({
				seatId,
				zoneId,
				reason: 'unknown-zone',
			})
			return []
		}
		return exactPolygonContainsBounds(exactZonePolygon(zone), exactBounds)
			? []
			: [{ seatId, zoneId }]
	})
	const isValid =
		seatCollisions.length === 0 &&
		overflows.length === 0 &&
		protectedVisualZoneIntrusions.length === 0 &&
		mainCirculationIntrusions.length === 0 &&
		seatZoneMisses.length === 0 &&
		seatZoneAssignmentErrors.length === 0

	return {
		profile,
		seatBounds,
		seatCollisions,
		overflows,
		protectedVisualZoneIntrusions,
		mainCirculationIntrusions,
		seatZoneMisses,
		seatZoneAssignmentErrors,
		isValid,
	}
}
