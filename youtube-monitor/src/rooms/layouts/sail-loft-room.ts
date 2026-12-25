import type { RoomLayout } from '../../types/room-layout'
import { scene } from '../scenes/sail-loft-room'

export const SailLoftRoom: RoomLayout = {
	scene,
	floor_image: '/images/rooms/sail-loft-room.png',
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
		{ id: 1, x: 1070, y: 291, rotate: 0 },
		{ id: 2, x: 1236, y: 291, rotate: 0 },
		{ id: 3, x: 390, y: 565, rotate: 0 },
		{ id: 4, x: 561, y: 565, rotate: 0 },
		{ id: 5, x: 733, y: 565, rotate: 0 },
		{ id: 6, x: 904, y: 565, rotate: 0 },
		{ id: 7, x: 1113, y: 532, rotate: 0 },
		{ id: 8, x: 1273, y: 645, rotate: 0 },
		{ id: 9, x: 31, y: 812, rotate: 0 },
		{ id: 10, x: 231, y: 812, rotate: 0 },
		{ id: 11, x: 430, y: 812, rotate: 0 },
		{ id: 12, x: 719, y: 800, rotate: 0 },
		{ id: 13, x: 1059, y: 800, rotate: 0 },
		{ id: 14, x: 1355, y: 784, rotate: 0 },
	],
	partitions: [],
}
