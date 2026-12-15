import type {
	OverlayZone,
	Point,
	RuntimeProfile,
	RuntimeRoomOverlayMap,
} from './overlay-map'
import { roomLayoutForProfile } from './overlay-map'
import { polygonContainsBounds, polygonOverlapsBounds } from './polygon-bounds'

const EPSILON = 1e-9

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
	reason: 'missing' | 'empty-zone-id' | 'unknown-zone'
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

export function rotatedRectBounds({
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
}): Bounds {
	const radians = (rotate * Math.PI) / 180
	const cosine = Math.cos(radians)
	const sine = Math.sin(radians)
	const corners = [
		{ x: 0, y: 0 },
		{ x: width, y: 0 },
		{ x: 0, y: height },
		{ x: width, y: height },
	].map((corner) => ({
		x: x + corner.x * cosine - corner.y * sine,
		y: y + corner.x * sine + corner.y * cosine,
	}))

	return {
		left: Math.min(...corners.map((corner) => corner.x)),
		top: Math.min(...corners.map((corner) => corner.y)),
		right: Math.max(...corners.map((corner) => corner.x)),
		bottom: Math.max(...corners.map((corner) => corner.y)),
	}
}

/** Border contact is allowed; positive-area overlap is not. */
export function boundsOverlap(first: Bounds, second: Bounds): boolean {
	return (
		first.left < second.right - EPSILON &&
		first.right > second.left + EPSILON &&
		first.top < second.bottom - EPSILON &&
		first.bottom > second.top + EPSILON
	)
}

function zonePoints(zone: OverlayZone): Point[] {
	if (zone.shape.type === 'polygon') {
		return zone.shape.points
	}
	const { x, y, width, height } = zone.shape
	return [
		{ x, y },
		{ x: x + width, y },
		{ x: x + width, y: y + height },
		{ x, y: y + height },
	]
}

export function boundsOverlapZone(bounds: Bounds, zone: OverlayZone): boolean {
	return polygonOverlapsBounds(zonePoints(zone), bounds)
}

function boundsInsideZone(bounds: Bounds, zone: OverlayZone): boolean {
	return polygonContainsBounds(zonePoints(zone), bounds)
}

export function validateRuntimeRoom(
	overlayMap: RuntimeRoomOverlayMap,
	profile: RuntimeProfile,
): RuntimeRoomValidation {
	const layout = roomLayoutForProfile(overlayMap, profile)
	const seatBounds = layout.seats.map((seat) => ({
		seatId: seat.id,
		...rotatedRectBounds({
			x: seat.x,
			y: seat.y,
			width: layout.seat_shape.width,
			height: layout.seat_shape.height,
			rotate: seat.rotate,
		}),
	}))
	const seatCollisions: SeatCollision[] = []
	for (let first = 0; first < seatBounds.length; first++) {
		for (let second = first + 1; second < seatBounds.length; second++) {
			if (boundsOverlap(seatBounds[first], seatBounds[second])) {
				seatCollisions.push({
					seatIds: [seatBounds[first].seatId, seatBounds[second].seatId],
				})
			}
		}
	}

	const overflows = seatBounds
		.filter(
			(bounds) =>
				bounds.left < -EPSILON ||
				bounds.top < -EPSILON ||
				bounds.right > layout.room_shape.width + EPSILON ||
				bounds.bottom > layout.room_shape.height + EPSILON,
		)
		.map((bounds) => bounds.seatId)
	const intrusions = (zones: OverlayZone[]): ZoneIntrusion[] =>
		seatBounds.flatMap((bounds) =>
			zones
				.filter((zone) => boundsOverlapZone(bounds, zone))
				.map((zone) => ({ seatId: bounds.seatId, zoneId: zone.id })),
		)
	const protectedVisualZoneIntrusions = intrusions(
		overlayMap.runtime_preview.protected_visual_zones,
	)
	const mainCirculationIntrusions = intrusions(
		overlayMap.runtime_preview.main_circulation,
	)
	const seatZoneAssignmentErrors: SeatZoneAssignmentError[] = []
	const seatZoneMisses = layout.seats.flatMap((seat) => {
		const zoneId = overlayMap.runtime_preview.seat_zone_by_seat_id?.[seat.id]
		if (zoneId === undefined) {
			seatZoneAssignmentErrors.push({
				seatId: seat.id,
				zoneId: null,
				reason: 'missing',
			})
			return []
		}
		if (zoneId.trim().length === 0) {
			seatZoneAssignmentErrors.push({
				seatId: seat.id,
				zoneId,
				reason: 'empty-zone-id',
			})
			return []
		}
		const zone = overlayMap.runtime_preview.seat_zones.find(
			(candidate) => candidate.id.trim().length > 0 && candidate.id === zoneId,
		)
		if (!zone) {
			seatZoneAssignmentErrors.push({
				seatId: seat.id,
				zoneId,
				reason: 'unknown-zone',
			})
			return []
		}
		const bounds = seatBounds.find((candidate) => candidate.seatId === seat.id)
		return bounds && !boundsInsideZone(bounds, zone)
			? [{ seatId: seat.id, zoneId }]
			: []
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
