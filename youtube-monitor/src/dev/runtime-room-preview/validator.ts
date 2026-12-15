import type {
	OverlayZone,
	Point,
	RuntimeProfile,
	RuntimeRoomOverlayMap,
} from './overlay-map'
import { roomLayoutForProfile } from './overlay-map'

const EPSILON = 1e-9
const AREA_EPSILON = 1e-3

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
	reason: 'missing' | 'unknown-zone'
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

type BoundsEdge = keyof Bounds

function pointInsideBoundsEdge(
	point: Point,
	bounds: Bounds,
	edge: BoundsEdge,
): boolean {
	switch (edge) {
		case 'left':
			return point.x >= bounds.left
		case 'right':
			return point.x <= bounds.right
		case 'top':
			return point.y >= bounds.top
		case 'bottom':
			return point.y <= bounds.bottom
	}
}

function boundsEdgeIntersection(
	start: Point,
	end: Point,
	bounds: Bounds,
	edge: BoundsEdge,
): Point {
	if (edge === 'left' || edge === 'right') {
		const x = bounds[edge]
		const ratio = (x - start.x) / (end.x - start.x)
		return { x, y: start.y + ratio * (end.y - start.y) }
	}
	const y = bounds[edge]
	const ratio = (y - start.y) / (end.y - start.y)
	return { x: start.x + ratio * (end.x - start.x), y }
}

/** Clip one polygon by one half-plane of the axis-aligned SeatBox bounds. */
function clipPolygonToBoundsEdge(
	polygon: Point[],
	bounds: Bounds,
	edge: BoundsEdge,
): Point[] {
	if (polygon.length === 0) {
		return []
	}
	const clipped: Point[] = []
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

function clipPolygonToBounds(polygon: Point[], bounds: Bounds): Point[] {
	let clipped = polygon
	for (const edge of ['left', 'right', 'top', 'bottom'] as const) {
		clipped = clipPolygonToBoundsEdge(clipped, bounds, edge)
		if (clipped.length === 0) {
			break
		}
	}
	return clipped
}

function polygonArea(polygon: Point[]): number {
	const doubledArea = polygon.reduce((area, point, index) => {
		const next = polygon[(index + 1) % polygon.length]
		return area + point.x * next.y - next.x * point.y
	}, 0)
	return Math.abs(doubledArea) / 2
}

function polygonBoundsIntersectionArea(
	polygon: Point[],
	bounds: Bounds,
): number {
	return polygonArea(clipPolygonToBounds(polygon, bounds))
}

export function boundsOverlapZone(bounds: Bounds, zone: OverlayZone): boolean {
	return polygonBoundsIntersectionArea(zonePoints(zone), bounds) > AREA_EPSILON
}

function boundsInsideZone(bounds: Bounds, zone: OverlayZone): boolean {
	const boundsArea = (bounds.right - bounds.left) * (bounds.bottom - bounds.top)
	return (
		polygonBoundsIntersectionArea(zonePoints(zone), bounds) >=
		boundsArea - AREA_EPSILON
	)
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
		const zone = overlayMap.runtime_preview.seat_zones.find(
			(candidate) => candidate.id === zoneId,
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
