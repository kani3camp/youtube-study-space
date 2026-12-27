import type { RoomLayout } from '../../types/room-layout'
import { scene } from '../scenes/pink-courtyard-room'

export const PinkCourtyardRoom: RoomLayout = {
	scene,
	floor_image: '/images/rooms/pink-courtyard-room.png',
	font_size_ratio: 0.015,
	room_shape: {
		width: 1520,
		height: 1000,
	},
	seat_shape: {
		width: 140,
		height: 100,
	},
	partition_shapes: [],
	seats: [
		{ id: 1, x: 63, y: 358, rotate: 0 },
		{ id: 2, x: 241, y: 358, rotate: 0 },
		{ id: 3, x: 418, y: 358, rotate: 0 },
		{ id: 4, x: 1052, y: 600, rotate: 0 },
		{ id: 5, x: 1211, y: 600, rotate: 0 },
		{ id: 6, x: 1368, y: 600, rotate: 0 },
		{ id: 7, x: 12, y: 700, rotate: 0 },
		{ id: 8, x: 164, y: 700, rotate: 0 },
		{ id: 9, x: 324, y: 700, rotate: 0 },
		{ id: 10, x: 484, y: 700, rotate: 0 },
		{ id: 11, x: 48, y: 860, rotate: 0 },
		{ id: 12, x: 312, y: 860, rotate: 0 },
		{ id: 13, x: 497, y: 865, rotate: 0 },
		{ id: 14, x: 762, y: 865, rotate: 0 },
		{ id: 15, x: 1122, y: 860, rotate: 0 },
		{ id: 16, x: 1368, y: 860, rotate: 0 },
	],
	partitions: [],
}
