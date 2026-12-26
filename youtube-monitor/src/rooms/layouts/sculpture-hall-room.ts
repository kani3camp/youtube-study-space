import type { RoomLayout } from '../../types/room-layout'
import { scene } from '../scenes/sculpture-hall-room'

export const SculptureHallRoom: RoomLayout = {
	scene,
	floor_image: '/images/rooms/sculpture-hall-room.png',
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
		{ id: 1, x: 20, y: 372, rotate: 0 },
		{ id: 2, x: 188, y: 262, rotate: 0 },
		{ id: 3, x: 12, y: 481, rotate: 0 },
		{ id: 4, x: 1158, y: 634, rotate: 0 },
		{ id: 5, x: 1306, y: 634, rotate: 0 },
		{ id: 6, x: 12, y: 690, rotate: 0 },
		{ id: 7, x: 447, y: 687, rotate: 0 },
		{ id: 8, x: 635, y: 687, rotate: 0 },
		{ id: 9, x: 823, y: 687, rotate: 0 },
		{ id: 10, x: 1010, y: 687, rotate: 0 },
		{ id: 11, x: 350, y: 850, rotate: 0 },
		{ id: 12, x: 597, y: 850, rotate: 0 },
		{ id: 13, x: 845, y: 850, rotate: 0 },
		{ id: 14, x: 1093, y: 850, rotate: 0 },
	],
	partitions: [],
}
