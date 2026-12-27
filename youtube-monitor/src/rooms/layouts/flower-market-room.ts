import type { RoomLayout } from '../../types/room-layout'
import { scene } from '../scenes/flower-market-room'

export const FlowerMarketRoom: RoomLayout = {
	scene,
	floor_image: '/images/rooms/flower-market-room.png',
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
		{ id: 1, x: 251, y: 233, rotate: 0 },
		{ id: 2, x: 415, y: 233, rotate: 0 },
		{ id: 3, x: 578, y: 233, rotate: 0 },
		{ id: 4, x: 741, y: 233, rotate: 0 },
		{ id: 5, x: 905, y: 233, rotate: 0 },
		{ id: 6, x: 1068, y: 233, rotate: 0 },
		{ id: 7, x: 447, y: 534, rotate: 0 },
		{ id: 8, x: 609, y: 534, rotate: 0 },
		{ id: 9, x: 771, y: 534, rotate: 0 },
		{ id: 10, x: 933, y: 534, rotate: 0 },
		{ id: 11, x: 528, y: 676, rotate: 0 },
		{ id: 12, x: 852, y: 676, rotate: 0 },
		{ id: 13, x: 39, y: 850, rotate: 0 },
		{ id: 14, x: 253, y: 850, rotate: 0 },
		{ id: 15, x: 1127, y: 850, rotate: 0 },
		{ id: 16, x: 1341, y: 850, rotate: 0 },
	],
	partitions: [],
}
