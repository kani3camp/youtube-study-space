import type { RoomLayout } from '../../types/room-layout'
import { scene } from '../scenes/snow-lodge-room'

export const SnowLodgeRoom: RoomLayout = {
	scene,
	floor_image: '/images/rooms/snow-lodge-room.png',
	font_size_ratio: 0.017,
	room_shape: {
		width: 1520,
		height: 1000,
	},
	seat_shape: {
		width: 230,
		height: 150,
	},
	partition_shapes: [],
	seats: [
		{ id: 1, x: 260, y: 230, rotate: 0 },
		{ id: 2, x: 645, y: 224, rotate: 0 },
		{ id: 3, x: 1013, y: 230, rotate: 0 },
		{ id: 4, x: 153, y: 610, rotate: 0 },
		{ id: 5, x: 1137, y: 610, rotate: 0 },
	],
	partitions: [],
}
