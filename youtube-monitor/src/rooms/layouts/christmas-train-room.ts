import type { RoomLayout } from '../../types/room-layout'

export const ChristmasTrainRoom: RoomLayout = {
	floor_image: '/images/rooms/christmas-train-room.png',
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
		{ id: 1, x: 126, y: 352, rotate: 0 },
		{ id: 2, x: 332, y: 352, rotate: 0 },
		{ id: 3, x: 560, y: 352, rotate: 0 },
		{ id: 4, x: 755, y: 352, rotate: 0 },
		{ id: 5, x: 953, y: 352, rotate: 0 },
		{ id: 6, x: 143, y: 839, rotate: 0 },
		{ id: 7, x: 296, y: 735, rotate: 0 },
		{ id: 8, x: 458, y: 742, rotate: 0 },
		{ id: 9, x: 681, y: 737, rotate: 0 },
		{ id: 10, x: 841, y: 737, rotate: 0 },
		{ id: 11, x: 1027, y: 737, rotate: 0 },
		{ id: 12, x: 1288, y: 842, rotate: 0 },
	],
	partitions: [],
}
