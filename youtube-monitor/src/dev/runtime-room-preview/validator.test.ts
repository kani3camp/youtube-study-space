import { caloRegressionOverlayMap, passingOverlayMap } from './fixtures'
import {
	type OverlayZone,
	type Point,
	type RuntimeRoomOverlayMap,
	roomLayoutForProfile,
} from './overlay-map'
import {
	boundsOverlap,
	boundsOverlapZone,
	rotatedRectBounds,
	validateRuntimeRoom,
} from './validator'

const expectBoundsCloseTo = (
	actual: ReturnType<typeof rotatedRectBounds>,
	expected: ReturnType<typeof rotatedRectBounds>,
) => {
	expect(actual.left).toBeCloseTo(expected.left)
	expect(actual.top).toBeCloseTo(expected.top)
	expect(actual.right).toBeCloseTo(expected.right)
	expect(actual.bottom).toBeCloseTo(expected.bottom)
}

const bothWindings = (points: Point[]): Point[][] => [
	points,
	[...points].reverse(),
]

test('rotate 0 keeps the original rectangle bounds', () => {
	expectBoundsCloseTo(
		rotatedRectBounds({ x: 10, y: 20, width: 140, height: 100, rotate: 0 }),
		{ left: 10, top: 20, right: 150, bottom: 120 },
	)
})

test('positive and negative rotation use the top-left transform origin', () => {
	expectBoundsCloseTo(
		rotatedRectBounds({ x: 10, y: 20, width: 140, height: 100, rotate: 90 }),
		{ left: -90, top: 20, right: 10, bottom: 160 },
	)
	expectBoundsCloseTo(
		rotatedRectBounds({ x: 10, y: 20, width: 140, height: 100, rotate: -90 }),
		{ left: 10, top: -120, right: 110, bottom: 20 },
	)
})

test('touching bounds are allowed while a one-pixel overlap is detected', () => {
	const first = { left: 0, top: 0, right: 140, bottom: 100 }
	expect(
		boundsOverlap(first, { left: 140, top: 0, right: 280, bottom: 100 }),
	).toBe(false)
	expect(
		boundsOverlap(first, { left: 139, top: 0, right: 279, bottom: 100 }),
	).toBe(true)
})

test('touching a rectangular protected zone is allowed', () => {
	const zone: OverlayZone = {
		id: 'zone',
		label: 'zone',
		shape: { type: 'rect', x: 140, y: 0, width: 100, height: 100 },
	}
	expect(
		boundsOverlapZone({ left: 0, top: 0, right: 140, bottom: 100 }, zone),
	).toBe(false)
	expect(
		boundsOverlapZone({ left: 0, top: 0, right: 141, bottom: 100 }, zone),
	).toBe(true)
})

test('polygon zones distinguish border contact from positive-area overlap', () => {
	const polygonPoints = [
		{ x: 140, y: 0 },
		{ x: 240, y: 0 },
		{ x: 240, y: 100 },
		{ x: 140, y: 100 },
	]
	const touchingZone: OverlayZone = {
		id: 'polygon-zone',
		label: 'polygon-zone',
		shape: { type: 'polygon', points: polygonPoints },
	}
	const bounds = { left: 0, top: 0, right: 140, bottom: 100 }
	expect(boundsOverlapZone(bounds, touchingZone)).toBe(false)

	const overlappingZone: OverlayZone = {
		...touchingZone,
		shape: {
			type: 'polygon',
			points: polygonPoints.map((point) => ({
				...point,
				x: point.x - 1,
			})),
		},
	}
	expect(boundsOverlapZone(bounds, overlappingZone)).toBe(true)
})

function overlayMapWithSeats(
	seats: RuntimeRoomOverlayMap['seats'],
): RuntimeRoomOverlayMap {
	return {
		floor_image: '',
		font_size_ratio: 0.015,
		room_shape: { width: 1520, height: 1000 },
		seat_shape: { width: 140, height: 100 },
		partition_shapes: [],
		partitions: [],
		seats,
		runtime_preview: {
			id: 'test',
			name: 'test',
			description: 'test',
			runtime_profile: 'general',
			camera_profile: 'test',
			protected_visual_zones: [],
			seat_zones: [],
			main_circulation: [],
		},
	}
}

function validateSeatZone(
	zone: OverlayZone,
	seat: RuntimeRoomOverlayMap['seats'][number],
) {
	const overlayMap = overlayMapWithSeats([seat])
	overlayMap.runtime_preview.seat_zones = [zone]
	overlayMap.runtime_preview.seat_zone_by_seat_id = { [seat.id]: zone.id }
	return validateRuntimeRoom(overlayMap, 'general').seatZoneMisses
}

const uShapedZone: OverlayZone = {
	id: 'u-shaped-zone',
	label: 'u-shaped-zone',
	shape: {
		type: 'polygon',
		points: [
			{ x: 60, y: 60 },
			{ x: 280, y: 60 },
			{ x: 280, y: 220 },
			{ x: 260, y: 220 },
			{ x: 260, y: 80 },
			{ x: 80, y: 80 },
			{ x: 80, y: 220 },
			{ x: 60, y: 220 },
		],
	},
}

function validateProtectedZoneSeat(
	seat: RuntimeRoomOverlayMap['seats'][number],
	zone: OverlayZone,
) {
	const overlayMap = overlayMapWithSeats([seat])
	overlayMap.runtime_preview.protected_visual_zones = [zone]
	overlayMap.runtime_preview.seat_zones = [
		{
			id: 'seat-zone',
			label: 'seat-zone',
			shape: { type: 'rect', x: 0, y: 0, width: 400, height: 300 },
		},
	]
	overlayMap.runtime_preview.seat_zone_by_seat_id = { [seat.id]: 'seat-zone' }
	return validateRuntimeRoom(overlayMap, 'general')
}

test('a tiny positive intrusion is detected in either winding', () => {
	const points = [
		{ x: 139, y: 100 },
		{ x: 1039, y: 99 },
		{ x: 140, y: 100 },
	]
	for (const winding of bothWindings(points)) {
		const result = validateProtectedZoneSeat(
			{ id: 1, x: 0, y: 0, rotate: 0 },
			{
				id: 'tiny-overlap',
				label: 'tiny-overlap',
				shape: { type: 'polygon', points: winding },
			},
		)
		expect(result.protectedVisualZoneIntrusions).toEqual([
			{ seatId: 1, zoneId: 'tiny-overlap' },
		])
		expect(result.isValid).toBe(false)
	}
})

test('boundary-only contact is not an intrusion in either winding', () => {
	const points = [
		{ x: 139, y: 100 },
		{ x: 1039, y: 101 },
		{ x: 140, y: 100 },
	]
	for (const winding of bothWindings(points)) {
		const result = validateProtectedZoneSeat(
			{ id: 1, x: 0, y: 0, rotate: 0 },
			{
				id: 'touching-zone',
				label: 'touching-zone',
				shape: { type: 'polygon', points: winding },
			},
		)
		expect(result.protectedVisualZoneIntrusions).toEqual([])
		expect(result.isValid).toBe(true)
	}
})

test('a fully outside polygon is disjoint in either winding', () => {
	const points = [
		{ x: 1000, y: 1000 },
		{ x: 1100, y: 1000 },
		{ x: 1100, y: 1100 },
		{ x: 1000, y: 1100 },
	]
	for (const winding of bothWindings(points)) {
		expect(
			boundsOverlapZone(
				{ left: 0, top: 0, right: 140, bottom: 100 },
				{
					id: 'outside',
					label: 'outside',
					shape: { type: 'polygon', points: winding },
				},
			),
		).toBe(false)
	}
})

test('a SeatBox inside a concave U-shaped opening does not intrude', () => {
	const result = validateProtectedZoneSeat(
		{ id: 1, x: 100, y: 100, rotate: 0 },
		uShapedZone,
	)
	expect(result.protectedVisualZoneIntrusions).toEqual([])
	expect(result.isValid).toBe(true)
})

test('border contact with a concave polygon is not an intrusion', () => {
	const result = validateProtectedZoneSeat(
		{ id: 1, x: 80, y: 100, rotate: 0 },
		uShapedZone,
	)
	expect(result.protectedVisualZoneIntrusions).toEqual([])
	expect(result.isValid).toBe(true)
})

test('a SeatBox fully contained by a rectangular Seat Zone is allowed', () => {
	const zone: OverlayZone = {
		id: 'seat-zone',
		label: 'seat-zone',
		shape: { type: 'rect', x: 0, y: 0, width: 200, height: 150 },
	}
	expect(validateSeatZone(zone, { id: 1, x: 20, y: 20, rotate: 0 })).toEqual([])
})

test('a SeatBox touching a polygon Seat Zone boundary is allowed', () => {
	const zone: OverlayZone = {
		id: 'seat-zone',
		label: 'seat-zone',
		shape: {
			type: 'polygon',
			points: [
				{ x: 0, y: 0 },
				{ x: 140, y: 0 },
				{ x: 140, y: 100 },
				{ x: 0, y: 100 },
			],
		},
	}
	expect(validateSeatZone(zone, { id: 1, x: 0, y: 0, rotate: 0 })).toEqual([])
})

test('a SeatBox extending outside a convex polygon Seat Zone is a miss', () => {
	const zone: OverlayZone = {
		id: 'seat-zone',
		label: 'seat-zone',
		shape: {
			type: 'polygon',
			points: [
				{ x: 0, y: 0 },
				{ x: 200, y: 0 },
				{ x: 0, y: 200 },
			],
		},
	}
	expect(validateSeatZone(zone, { id: 1, x: 20, y: 20, rotate: 0 })).toEqual([
		{ seatId: 1, zoneId: 'seat-zone' },
	])
})

test('a SeatBox crossing a concave polygon notch is a miss even when all corners are inside', () => {
	const zone: OverlayZone = {
		id: 'seat-zone',
		label: 'seat-zone',
		shape: {
			type: 'polygon',
			points: [
				{ x: -20, y: -20 },
				{ x: 60, y: -20 },
				{ x: 60, y: 50 },
				{ x: 80, y: 50 },
				{ x: 80, y: -20 },
				{ x: 160, y: -20 },
				{ x: 160, y: 120 },
				{ x: -20, y: 120 },
			],
		},
	}
	expect(validateSeatZone(zone, { id: 1, x: 0, y: 0, rotate: 0 })).toEqual([
		{ seatId: 1, zoneId: 'seat-zone' },
	])
})

test('a diagonal concave notch through the SeatBox corners is a Seat Zone miss', () => {
	const zone: OverlayZone = {
		id: 'seat-zone',
		label: 'seat-zone',
		shape: {
			type: 'polygon',
			points: [
				{ x: 80, y: 80 },
				{ x: 260, y: 80 },
				{ x: 260, y: 100 },
				{ x: 100, y: 100 },
				{ x: 240, y: 200 },
				{ x: 260, y: 200 },
				{ x: 260, y: 220 },
				{ x: 80, y: 220 },
			],
		},
	}
	expect(validateSeatZone(zone, { id: 1, x: 100, y: 100, rotate: 0 })).toEqual([
		{ seatId: 1, zoneId: 'seat-zone' },
	])
})

test('a tiny positive Seat Zone escape is detected in either winding', () => {
	const points = [
		{ x: 0, y: 0 },
		{ x: 1100, y: 0 },
		{ x: 1039, y: 99 },
		{ x: 139, y: 100 },
		{ x: 139, y: 1000 },
		{ x: 0, y: 1000 },
	]
	for (const winding of bothWindings(points)) {
		expect(
			validateSeatZone(
				{
					id: 'seat-zone',
					label: 'seat-zone',
					shape: { type: 'polygon', points: winding },
				},
				{ id: 1, x: 0, y: 0, rotate: 0 },
			),
		).toEqual([{ seatId: 1, zoneId: 'seat-zone' }])
	}
})

test('a seat may touch the room edge but one-pixel overflow is detected', () => {
	const exactEdge = validateRuntimeRoom(
		overlayMapWithSeats([{ id: 1, x: 1380, y: 900, rotate: 0 }]),
		'general',
	)
	expect(exactEdge.overflows).toEqual([])

	const overflow = validateRuntimeRoom(
		overlayMapWithSeats([{ id: 1, x: 1381, y: 900, rotate: 0 }]),
		'general',
	)
	expect(overflow.overflows).toEqual([1])
})

test('all colliding pairs are reported for multiple SeatBoxes', () => {
	const result = validateRuntimeRoom(
		overlayMapWithSeats([
			{ id: 1, x: 0, y: 0, rotate: 0 },
			{ id: 2, x: 139, y: 0, rotate: 0 },
			{ id: 3, x: 278, y: 0, rotate: 0 },
		]),
		'general',
	)
	expect(result.seatCollisions).toEqual([
		{ seatIds: [1, 2] },
		{ seatIds: [2, 3] },
	])
})

function validateZoneIds(definitionId: string, assignmentId: string) {
	const overlayMap = overlayMapWithSeats([{ id: 7, x: 20, y: 20, rotate: 0 }])
	overlayMap.runtime_preview.seat_zones = [
		{
			id: definitionId,
			label: 'seat-zone',
			shape: { type: 'rect', x: 0, y: 0, width: 200, height: 200 },
		},
	]
	overlayMap.runtime_preview.seat_zone_by_seat_id = { 7: assignmentId }
	return validateRuntimeRoom(overlayMap, 'general')
}

test('a seat without a Seat Zone assignment is invalid', () => {
	const result = validateRuntimeRoom(
		overlayMapWithSeats([{ id: 7, x: 20, y: 20, rotate: 0 }]),
		'general',
	)
	expect(result.seatZoneAssignmentErrors).toEqual([
		{ seatId: 7, zoneId: null, reason: 'missing' },
	])
	expect(result.isValid).toBe(false)
})

test('empty definition and assignment IDs do not match', () => {
	const result = validateZoneIds('', '')
	expect(result.seatZoneAssignmentErrors).toEqual([
		{ seatId: 7, zoneId: '', reason: 'empty-zone-id' },
	])
	expect(result.isValid).toBe(false)
})

test('an empty assignment ID is invalid beside a valid definition', () => {
	const result = validateZoneIds('seat-zone', '')
	expect(result.seatZoneAssignmentErrors).toEqual([
		{ seatId: 7, zoneId: '', reason: 'empty-zone-id' },
	])
	expect(result.isValid).toBe(false)
})

test('an empty definition ID cannot satisfy a nonempty assignment', () => {
	const result = validateZoneIds('', 'seat-zone')
	expect(result.seatZoneAssignmentErrors).toEqual([
		{ seatId: 7, zoneId: 'seat-zone', reason: 'unknown-zone' },
	])
	expect(result.isValid).toBe(false)
})

test('a whitespace-only assignment ID is invalid', () => {
	const result = validateZoneIds('   ', '   ')
	expect(result.seatZoneAssignmentErrors).toEqual([
		{ seatId: 7, zoneId: '   ', reason: 'empty-zone-id' },
	])
	expect(result.isValid).toBe(false)
})

test('a Seat Zone reference to an unknown ID is invalid', () => {
	const result = validateZoneIds('seat-zone', 'sz')
	expect(result.seatZoneAssignmentErrors).toEqual([
		{ seatId: 7, zoneId: 'sz', reason: 'unknown-zone' },
	])
	expect(result.isValid).toBe(false)
})

test('quarter-turn rotated seats touching boundaries pass without rounding false positives', () => {
	const cases = [
		{
			name: '90 degrees touching x=100 and left room edge',
			seat: { id: 1, x: 100, y: 200, rotate: 90 },
			expectedBounds: { left: 0, top: 200, right: 100, bottom: 340 },
			seatZone: { x: 0, y: 200, width: 100, height: 140 },
			adjacentZone: { x: 100, y: 200, width: 100, height: 140 },
			adjacentSeat: { id: 2, x: 100, y: 200, rotate: 0 },
		},
		{
			name: '180 degrees touching x=100, y=100, x=240, y=200',
			seat: { id: 1, x: 240, y: 200, rotate: 180 },
			expectedBounds: { left: 100, top: 100, right: 240, bottom: 200 },
			seatZone: { x: 100, y: 100, width: 140, height: 100 },
			adjacentZone: { x: 240, y: 100, width: 100, height: 100 },
			adjacentSeat: { id: 2, x: 240, y: 100, rotate: 0 },
		},
		{
			name: '270 degrees touching x=100, y=100, x=200, y=240',
			seat: { id: 1, x: 100, y: 240, rotate: 270 },
			expectedBounds: { left: 100, top: 100, right: 200, bottom: 240 },
			seatZone: { x: 100, y: 100, width: 100, height: 140 },
			adjacentZone: { x: 200, y: 100, width: 100, height: 140 },
			adjacentSeat: { id: 2, x: 200, y: 100, rotate: 0 },
		},
	] as const

	for (const testCase of cases) {
		expect(
			rotatedRectBounds({
				x: testCase.seat.x,
				y: testCase.seat.y,
				width: 140,
				height: 100,
				rotate: testCase.seat.rotate,
			}),
		).toEqual(testCase.expectedBounds)

		const adjacentSeatMap = overlayMapWithSeats([
			testCase.seat,
			testCase.adjacentSeat,
		])
		adjacentSeatMap.runtime_preview.seat_zones = [
			{
				id: 'SZ-rotated',
				label: 'SZ-rotated',
				shape: { type: 'rect', ...testCase.seatZone },
			},
			{
				id: 'SZ-adjacent',
				label: 'SZ-adjacent',
				shape: {
					type: 'rect',
					x: testCase.adjacentSeat.x,
					y: testCase.adjacentSeat.y,
					width: 140,
					height: 100,
				},
			},
		]
		adjacentSeatMap.runtime_preview.seat_zone_by_seat_id = {
			1: 'SZ-rotated',
			2: 'SZ-adjacent',
		}

		const touchingZonesMap = overlayMapWithSeats([testCase.seat])
		touchingZonesMap.runtime_preview.seat_zones = [
			{
				id: 'SZ-rotated',
				label: 'SZ-rotated',
				shape: { type: 'rect', ...testCase.seatZone },
			},
		]
		touchingZonesMap.runtime_preview.protected_visual_zones = [
			{
				id: 'PVZ-touching',
				label: 'PVZ-touching',
				shape: { type: 'rect', ...testCase.adjacentZone },
			},
		]
		touchingZonesMap.runtime_preview.main_circulation = [
			{
				id: 'MC-touching',
				label: 'MC-touching',
				shape: { type: 'rect', ...testCase.adjacentZone },
			},
		]
		touchingZonesMap.runtime_preview.seat_zone_by_seat_id = { 1: 'SZ-rotated' }

		const touchingResult = validateRuntimeRoom(touchingZonesMap, 'general')
		expect(touchingResult.overflows).toEqual([])
		expect(touchingResult.seatZoneMisses).toEqual([])
		expect(touchingResult.protectedVisualZoneIntrusions).toEqual([])
		expect(touchingResult.mainCirculationIntrusions).toEqual([])
		expect(touchingResult.isValid).toBe(true)

		const adjacentSeatResult = validateRuntimeRoom(adjacentSeatMap, 'general')
		expect(adjacentSeatResult.seatCollisions).toEqual([])
		expect(adjacentSeatResult.isValid).toBe(true)
	}
})

test('a 90-degree rotated seat crossing x=100 by a tiny margin still fails', () => {
	const overlayMap = overlayMapWithSeats([
		{ id: 1, x: 100.0001, y: 200, rotate: 90 },
	])
	overlayMap.runtime_preview.seat_zones = [
		{
			id: 'SZ-left',
			label: 'SZ-left',
			shape: { type: 'rect', x: 0, y: 200, width: 100, height: 140 },
		},
	]
	overlayMap.runtime_preview.protected_visual_zones = [
		{
			id: 'PVZ-right',
			label: 'PVZ-right',
			shape: { type: 'rect', x: 100, y: 200, width: 100, height: 140 },
		},
	]
	overlayMap.runtime_preview.main_circulation = [
		{
			id: 'MC-right',
			label: 'MC-right',
			shape: { type: 'rect', x: 100, y: 200, width: 100, height: 140 },
		},
	]
	overlayMap.runtime_preview.seat_zone_by_seat_id = { 1: 'SZ-left' }

	const result = validateRuntimeRoom(overlayMap, 'general')
	expect(result.seatZoneMisses).toEqual([{ seatId: 1, zoneId: 'SZ-left' }])
	expect(result.protectedVisualZoneIntrusions).toEqual([
		{ seatId: 1, zoneId: 'PVZ-right' },
	])
	expect(result.mainCirculationIntrusions).toEqual([
		{ seatId: 1, zoneId: 'MC-right' },
	])
	expect(result.isValid).toBe(false)
})

test('60-degree and other 30-degree-multiple rotations use exact half components at boundaries', () => {
	const bounds60 = rotatedRectBounds({
		x: 100,
		y: 200,
		width: 140,
		height: 100,
		rotate: 60,
	})
	expect(bounds60.right).toBe(170)
	expect(bounds60.top).toBe(200)

	const makeBoundaryMap = (boundaryX: number) => {
		const overlayMap = overlayMapWithSeats([
			{ id: 1, x: 100, y: 200, rotate: 60 },
		])
		overlayMap.room_shape = { width: boundaryX, height: 1000 }
		overlayMap.runtime_preview.seat_zones = [
			{
				id: 'SZ-60',
				label: 'SZ-60',
				shape: { type: 'rect', x: 0, y: 200, width: boundaryX, height: 300 },
			},
		]
		overlayMap.runtime_preview.protected_visual_zones = [
			{
				id: 'PVZ-60',
				label: 'PVZ-60',
				shape: {
					type: 'rect',
					x: boundaryX,
					y: 200,
					width: 100,
					height: 300,
				},
			},
		]
		overlayMap.runtime_preview.main_circulation = [
			{
				id: 'MC-60',
				label: 'MC-60',
				shape: {
					type: 'rect',
					x: boundaryX,
					y: 200,
					width: 100,
					height: 300,
				},
			},
		]
		overlayMap.runtime_preview.seat_zone_by_seat_id = { 1: 'SZ-60' }
		return overlayMap
	}

	const touching = validateRuntimeRoom(makeBoundaryMap(170), 'general')
	expect(touching.overflows).toEqual([])
	expect(touching.seatZoneMisses).toEqual([])
	expect(touching.protectedVisualZoneIntrusions).toEqual([])
	expect(touching.mainCirculationIntrusions).toEqual([])
	expect(touching.isValid).toBe(true)

	const crossing = validateRuntimeRoom(makeBoundaryMap(169.9999), 'general')
	expect(crossing.overflows).toEqual([1])
	expect(crossing.seatZoneMisses).toEqual([{ seatId: 1, zoneId: 'SZ-60' }])
	expect(crossing.protectedVisualZoneIntrusions).toEqual([
		{ seatId: 1, zoneId: 'PVZ-60' },
	])
	expect(crossing.mainCirculationIntrusions).toEqual([
		{ seatId: 1, zoneId: 'MC-60' },
	])
	expect(crossing.isValid).toBe(false)

	// Representative 30-degree multiples with exact ±1/2 components (30°, 120°, 300° / -60° / 420°).
	const cases = [
		{
			seat: { id: 1, x: 100, y: 200, rotate: 30 },
			exactEdge: { key: 'left' as const, value: 50 },
			seatZone: { x: 50, y: 200, width: 300, height: 300 },
			touchingZone: { x: 0, y: 200, width: 50, height: 300 },
		},
		{
			seat: { id: 1, x: 200, y: 200, rotate: 120 },
			exactEdge: { key: 'top' as const, value: 150 },
			seatZone: { x: 0, y: 150, width: 200, height: 300 },
			touchingZone: { x: 0, y: 0, width: 200, height: 150 },
		},
		{
			seat: { id: 1, x: 100, y: 300, rotate: 300 },
			exactEdge: { key: 'bottom' as const, value: 350 },
			seatZone: { x: 100, y: 100, width: 300, height: 250 },
			touchingZone: { x: 100, y: 350, width: 300, height: 100 },
		},
		{
			seat: { id: 1, x: 100, y: 200, rotate: 420 },
			exactEdge: { key: 'right' as const, value: 170 },
			seatZone: { x: 0, y: 200, width: 170, height: 300 },
			touchingZone: { x: 170, y: 200, width: 100, height: 300 },
		},
	]

	for (const testCase of cases) {
		const bounds = rotatedRectBounds({
			x: testCase.seat.x,
			y: testCase.seat.y,
			width: 140,
			height: 100,
			rotate: testCase.seat.rotate,
		})
		expect(bounds[testCase.exactEdge.key]).toBe(testCase.exactEdge.value)

		const overlayMap = overlayMapWithSeats([testCase.seat])
		overlayMap.runtime_preview.seat_zones = [
			{
				id: 'SZ-angle',
				label: 'SZ-angle',
				shape: { type: 'rect', ...testCase.seatZone },
			},
		]
		overlayMap.runtime_preview.protected_visual_zones = [
			{
				id: 'PVZ-angle',
				label: 'PVZ-angle',
				shape: { type: 'rect', ...testCase.touchingZone },
			},
		]
		overlayMap.runtime_preview.main_circulation = [
			{
				id: 'MC-angle',
				label: 'MC-angle',
				shape: { type: 'rect', ...testCase.touchingZone },
			},
		]
		overlayMap.runtime_preview.seat_zone_by_seat_id = { 1: 'SZ-angle' }

		const result = validateRuntimeRoom(overlayMap, 'general')
		expect(result.seatZoneMisses).toEqual([])
		expect(result.protectedVisualZoneIntrusions).toEqual([])
		expect(result.mainCirculationIntrusions).toEqual([])
		expect(result.isValid).toBe(true)
	}
})

test('tiny non-zero rotation angles are not rounded to zero and still detect overflow', () => {
	const positiveTilt = overlayMapWithSeats([
		{ id: 1, x: 0, y: 200, rotate: 1e-14 },
	])
	positiveTilt.runtime_preview.seat_zones = [
		{
			id: 'SZ-edge',
			label: 'SZ-edge',
			shape: { type: 'rect', x: 0, y: 200, width: 140, height: 100 },
		},
	]
	positiveTilt.runtime_preview.seat_zone_by_seat_id = { 1: 'SZ-edge' }

	const positiveResult = validateRuntimeRoom(positiveTilt, 'general')
	expect(positiveResult.overflows).toEqual([1])
	expect(positiveResult.seatZoneMisses).toEqual([
		{ seatId: 1, zoneId: 'SZ-edge' },
	])
	expect(positiveResult.isValid).toBe(false)

	const negativeTiltTopRoomEdge = overlayMapWithSeats([
		{ id: 1, x: 0, y: 0, rotate: -1e-14 },
	])
	negativeTiltTopRoomEdge.runtime_preview.seat_zones = [
		{
			id: 'SZ-top',
			label: 'SZ-top',
			shape: { type: 'rect', x: 0, y: 0, width: 140, height: 100 },
		},
	]
	negativeTiltTopRoomEdge.runtime_preview.seat_zone_by_seat_id = { 1: 'SZ-top' }

	const negativeTopResult = validateRuntimeRoom(
		negativeTiltTopRoomEdge,
		'general',
	)
	expect(negativeTopResult.overflows).toEqual([1])
	expect(negativeTopResult.seatZoneMisses).toEqual([
		{ seatId: 1, zoneId: 'SZ-top' },
	])
	expect(negativeTopResult.isValid).toBe(false)

	const negativeTiltSeatZoneEdge = overlayMapWithSeats([
		{ id: 1, x: 0, y: 200, rotate: -1e-14 },
	])
	negativeTiltSeatZoneEdge.runtime_preview.seat_zones = [
		{
			id: 'SZ-edge',
			label: 'SZ-edge',
			shape: { type: 'rect', x: 0, y: 200, width: 140, height: 100 },
		},
	]
	negativeTiltSeatZoneEdge.runtime_preview.seat_zone_by_seat_id = {
		1: 'SZ-edge',
	}

	const negativeZoneResult = validateRuntimeRoom(
		negativeTiltSeatZoneEdge,
		'general',
	)
	expect(negativeZoneResult.seatZoneMisses).toEqual([
		{ seatId: 1, zoneId: 'SZ-edge' },
	])
	expect(negativeZoneResult.isValid).toBe(false)
})

test('very large finite rotation angles normalize safely without overflowing radians', () => {
	for (const rotate of [1e308, -1e308]) {
		const bounds = rotatedRectBounds({
			x: 300,
			y: 300,
			width: 140,
			height: 100,
			rotate,
		})
		expect(Number.isFinite(bounds.left)).toBe(true)
		expect(Number.isFinite(bounds.top)).toBe(true)
		expect(Number.isFinite(bounds.right)).toBe(true)
		expect(Number.isFinite(bounds.bottom)).toBe(true)
		expect(bounds.right).toBeGreaterThan(bounds.left)
		expect(bounds.bottom).toBeGreaterThan(bounds.top)
	}
})

test('decimal coordinates touching a shared boundary pass without IEEE-754 addition drift', () => {
	expect(
		rotatedRectBounds({ x: 100.2, y: 0, width: 140.4, height: 100, rotate: 0 }),
	).toEqual({
		left: 100.2,
		top: 0,
		right: 240.6,
		bottom: 100,
	})

	const overlayMap = overlayMapWithSeats([
		{ id: 1, x: 100.2, y: 0, rotate: 0 },
		{ id: 2, x: 240.6, y: 0, rotate: 0 },
	])
	overlayMap.seat_shape = { width: 140.4, height: 100 }
	overlayMap.room_shape = { width: 381, height: 100 }
	overlayMap.runtime_preview.seat_zones = [
		{
			id: 'SZ-decimal',
			label: 'SZ-decimal',
			shape: {
				type: 'polygon',
				points: [
					{ x: 100.2, y: 0 },
					{ x: 240.6, y: 0 },
					{ x: 240.6, y: 100 },
					{ x: 100.2, y: 100 },
				],
			},
		},
		{
			id: 'SZ-next',
			label: 'SZ-next',
			shape: { type: 'rect', x: 240.6, y: 0, width: 140.4, height: 100 },
		},
	]
	overlayMap.runtime_preview.protected_visual_zones = [
		{
			id: 'PVZ-decimal-edge',
			label: 'PVZ-decimal-edge',
			shape: { type: 'rect', x: 0, y: 0, width: 100.2, height: 100 },
		},
	]
	overlayMap.runtime_preview.main_circulation = [
		{
			id: 'MC-decimal-edge',
			label: 'MC-decimal-edge',
			shape: { type: 'rect', x: 0, y: 0, width: 100.2, height: 100 },
		},
	]
	overlayMap.runtime_preview.seat_zone_by_seat_id = {
		1: 'SZ-decimal',
		2: 'SZ-next',
	}

	const result = validateRuntimeRoom(overlayMap, 'general')
	expect(result.seatCollisions).toEqual([])
	expect(result.overflows).toEqual([])
	expect(result.protectedVisualZoneIntrusions).toEqual([])
	expect(result.mainCirculationIntrusions).toEqual([])
	expect(result.seatZoneMisses).toEqual([])
	expect(result.isValid).toBe(true)

	// Crossing 240.6 into a zone starting at 240.6 is still caught.
	const singleSeatMap = overlayMapWithSeats([
		{ id: 1, x: 100.2, y: 0, rotate: 0 },
	])
	singleSeatMap.seat_shape = { width: 140.4, height: 100 }
	singleSeatMap.room_shape = { width: 240.6, height: 100 }
	singleSeatMap.runtime_preview.seat_zones = [
		{
			id: 'SZ-rect',
			label: 'SZ-rect',
			shape: { type: 'rect', x: 100.2, y: 0, width: 140.4, height: 100 },
		},
	]
	singleSeatMap.runtime_preview.protected_visual_zones = [
		{
			id: 'PVZ-right',
			label: 'PVZ-right',
			shape: { type: 'rect', x: 240.6, y: 0, width: 50, height: 100 },
		},
	]
	singleSeatMap.runtime_preview.main_circulation = [
		{
			id: 'MC-right',
			label: 'MC-right',
			shape: { type: 'rect', x: 240.6, y: 0, width: 50, height: 100 },
		},
	]
	singleSeatMap.runtime_preview.seat_zone_by_seat_id = { 1: 'SZ-rect' }
	expect(validateRuntimeRoom(singleSeatMap, 'general').isValid).toBe(true)

	// A tiny positive overlap between decimal seats is still detected.
	expect(
		boundsOverlap(
			{ left: 100.2, top: 0, right: 240.6, bottom: 100 },
			{ left: 240.5999999999, top: 0, right: 381, bottom: 100 },
		),
	).toBe(true)
})

test('duplicate Seat Zone IDs fail deterministically regardless of definition order', () => {
	const containingZone: OverlayZone = {
		id: 'SZ-dup',
		label: 'contains seat',
		shape: { type: 'rect', x: 0, y: 0, width: 200, height: 200 },
	}
	const nonContainingZone: OverlayZone = {
		id: 'SZ-dup',
		label: 'misses seat',
		shape: { type: 'rect', x: 500, y: 500, width: 200, height: 200 },
	}
	const uniqueZone: OverlayZone = {
		id: 'SZ-unique',
		label: 'unique zone',
		shape: { type: 'rect', x: 300, y: 0, width: 200, height: 200 },
	}

	const runWithOrder = (zones: OverlayZone[]) => {
		const overlayMap = overlayMapWithSeats([
			{ id: 1, x: 20, y: 20, rotate: 0 },
			{ id: 2, x: 320, y: 20, rotate: 0 },
		])
		overlayMap.runtime_preview.seat_zones = zones
		overlayMap.runtime_preview.seat_zone_by_seat_id = {
			1: 'SZ-dup',
			2: 'SZ-unique',
		}
		return validateRuntimeRoom(overlayMap, 'general')
	}

	const containingFirst = runWithOrder([
		containingZone,
		nonContainingZone,
		uniqueZone,
	])
	const missingFirst = runWithOrder([
		nonContainingZone,
		containingZone,
		uniqueZone,
	])

	expect(containingFirst).toEqual(missingFirst)
	expect(containingFirst.seatZoneAssignmentErrors).toEqual([
		{ seatId: 1, zoneId: 'SZ-dup', reason: 'duplicate-zone-id' },
	])
	expect(containingFirst.seatZoneMisses).toEqual([])
	expect(containingFirst.isValid).toBe(false)
})

test('Seat Zone IDs that collide after trimming are reported as duplicate regardless of order', () => {
	const exactIdZone: OverlayZone = {
		id: 'SZ-dup',
		label: 'contains seat',
		shape: { type: 'rect', x: 0, y: 0, width: 200, height: 200 },
	}
	const paddedIdZone: OverlayZone = {
		id: '  SZ-dup  ',
		label: 'misses seat',
		shape: { type: 'rect', x: 500, y: 500, width: 200, height: 200 },
	}

	const runWithOrder = (zones: OverlayZone[]) => {
		const overlayMap = overlayMapWithSeats([{ id: 7, x: 20, y: 20, rotate: 0 }])
		overlayMap.runtime_preview.seat_zones = zones
		overlayMap.runtime_preview.seat_zone_by_seat_id = { 7: 'SZ-dup' }
		return validateRuntimeRoom(overlayMap, 'general')
	}

	const firstOrder = runWithOrder([exactIdZone, paddedIdZone])
	const reversedOrder = runWithOrder([paddedIdZone, exactIdZone])

	expect(firstOrder).toEqual(reversedOrder)
	expect(firstOrder.seatZoneAssignmentErrors).toEqual([
		{ seatId: 7, zoneId: 'SZ-dup', reason: 'duplicate-zone-id' },
	])
	expect(firstOrder.seatZoneMisses).toEqual([])
	expect(firstOrder.isValid).toBe(false)
})

test('the source profile preserves fixture seat dimensions for collision checks', () => {
	const overlayMap = overlayMapWithSeats([
		{ id: 1, x: 100, y: 100, rotate: 0 },
		{ id: 2, x: 250, y: 100, rotate: 0 },
	])
	overlayMap.seat_shape = { width: 180, height: 100 }
	const result = validateRuntimeRoom(overlayMap, 'general')
	expect(result.seatCollisions).toEqual([{ seatIds: [1, 2] }])
	expect(result.isValid).toBe(false)
})

test('both preserves general fixture dimensions and uses member comparison dimensions', () => {
	const overlayMap = overlayMapWithSeats([
		{ id: 1, x: 100, y: 100, rotate: 0 },
		{ id: 2, x: 250, y: 100, rotate: 0 },
	])
	overlayMap.runtime_preview.runtime_profile = 'both'
	overlayMap.seat_shape = { width: 180, height: 100 }

	const generalLayout = roomLayoutForProfile(overlayMap, 'general')
	expect(generalLayout.seat_shape).toEqual({ width: 180, height: 100 })
	const general = validateRuntimeRoom(overlayMap, 'general')
	expect(general.seatCollisions).toEqual([{ seatIds: [1, 2] }])
	expect(general.isValid).toBe(false)

	const memberLayout = roomLayoutForProfile(overlayMap, 'member')
	expect(memberLayout.seat_shape).toEqual({ width: 230, height: 150 })
	const member = validateRuntimeRoom(overlayMap, 'member')
	expect(member.seatBounds[0].right - member.seatBounds[0].left).toBe(230)
	expect(member.seatBounds[0].bottom - member.seatBounds[0].top).toBe(150)
})

test('only comparison profiles use representative seat dimensions', () => {
	const overlayMap = overlayMapWithSeats([{ id: 1, x: 100, y: 100, rotate: 0 }])
	overlayMap.seat_shape = { width: 180, height: 120 }
	expect(roomLayoutForProfile(overlayMap, 'general').seat_shape).toEqual({
		width: 180,
		height: 120,
	})
	expect(roomLayoutForProfile(overlayMap, 'member').seat_shape).toEqual({
		width: 230,
		height: 150,
	})
})

test('the passing fixture passes both representative runtime profiles', () => {
	expect(validateRuntimeRoom(passingOverlayMap, 'general').isValid).toBe(true)
	expect(validateRuntimeRoom(passingOverlayMap, 'member').isValid).toBe(true)
})

test('the Calo regression fixture preserves known UI incompatibilities', () => {
	const general = validateRuntimeRoom(caloRegressionOverlayMap, 'general')
	expect(general.seatCollisions).toContainEqual({ seatIds: [4, 5] })
	expect(general.protectedVisualZoneIntrusions).toContainEqual({
		seatId: 7,
		zoneId: 'PVZ-harbor-view',
	})
	expect(general.mainCirculationIntrusions).toEqual(
		expect.arrayContaining([
			{ seatId: 8, zoneId: 'MC-harbor-spine' },
			{ seatId: 9, zoneId: 'MC-harbor-spine' },
		]),
	)
	expect(general.isValid).toBe(false)

	const member = validateRuntimeRoom(caloRegressionOverlayMap, 'member')
	expect(member.seatCollisions.length).toBeGreaterThan(
		general.seatCollisions.length,
	)
	expect(member.isValid).toBe(false)
})
