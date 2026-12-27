import type { RoomLayout } from '../../types/room-layout'
import { scene } from '../scenes/airport-lounge-room'

export const AirportLoungeRoom: RoomLayout = {
	scene,
	floor_image: '/images/rooms/airport-lounge-room.png',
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
		{ id: 1, x: 261, y: 486, rotate: 0 },
		{ id: 2, x: 450, y: 486, rotate: 0 },
		{ id: 3, x: 639, y: 486, rotate: 0 },
		{ id: 4, x: 828, y: 486, rotate: 0 },
		{ id: 5, x: 1140, y: 562, rotate: 0 },
		{ id: 6, x: 110, y: 545, rotate: 0 },
		{ id: 7, x: 1326, y: 605, rotate: 0 },
		{ id: 8, x: 953, y: 628, rotate: 0 },
		{ id: 9, x: 323, y: 630, rotate: 0 },
		{ id: 10, x: 503, y: 630, rotate: 0 },
		{ id: 11, x: 1178, y: 671, rotate: 0 },
		{ id: 12, x: 1307, y: 780, rotate: 0 },
		{ id: 13, x: 246, y: 796, rotate: 0 },
		{ id: 14, x: 568, y: 796, rotate: 0 },
	],
	partitions: [],
}
