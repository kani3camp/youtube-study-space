import type { RoomLayout } from '../../types/room-layout'
import { scene } from '../scenes/forest-retreat-room'

export const ForestRetreatRoom: RoomLayout = {
	scene,
	floor_image: '/images/rooms/forest-retreat-room.png',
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
		{ id: 1, x: 160, y: 132, rotate: 0 },
		{ id: 2, x: 610, y: 132, rotate: 0 },
		{ id: 3, x: 1141, y: 216, rotate: 0 },
		{ id: 4, x: 246, y: 688, rotate: 0 },
		{ id: 5, x: 975, y: 688, rotate: 0 },
	],
	partitions: [],
}
