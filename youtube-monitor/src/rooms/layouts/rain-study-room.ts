import type { RoomLayout } from '../../types/room-layout'
import { scene } from '../scenes/rain-study-room'

export const RainStudyRoom: RoomLayout = {
	scene,
	floor_image: '/images/rooms/rain-study-room.png',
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
		{ id: 1, x: 345, y: 143, rotate: 0 },
		{ id: 2, x: 1061, y: 130, rotate: 0 },
		{ id: 3, x: 243, y: 428, rotate: 0 },
		{ id: 4, x: 1093, y: 666, rotate: 0 },
		{ id: 5, x: 245, y: 736, rotate: 0 },
	],
	partitions: [],
}
