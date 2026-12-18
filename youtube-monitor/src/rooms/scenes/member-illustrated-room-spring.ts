import type { RoomScene } from '../../types/room-layout'

// scripts/import-room-scene.mjs が書き出すファイル。手で直さず、取り込み直す。
export const scene: RoomScene = {
	frames: [
		{
			at: '04:40',
			image:
				'/images/rooms/member-illustrated-room-spring/night-off-061625fb.avif',
		},
		{
			at: '05:45',
			image:
				'/images/rooms/member-illustrated-room-spring/hour-0545-1963665e.avif',
		},
		{
			at: '06:50',
			image:
				'/images/rooms/member-illustrated-room-spring/hour-0650-11b56f41.avif',
		},
		{
			at: '10:30',
			image: '/images/rooms/member-illustrated-room-spring/day-18411dbf.avif',
		},
		{
			at: '15:00',
			image:
				'/images/rooms/member-illustrated-room-spring/hour-1500-41fae63a.avif',
		},
		{
			at: '17:15',
			image:
				'/images/rooms/member-illustrated-room-spring/hour-1715-498a1d82.avif',
		},
		{
			at: '18:15',
			image:
				'/images/rooms/member-illustrated-room-spring/hour-1815-21e7c4de.avif',
		},
		{
			at: '19:30',
			image:
				'/images/rooms/member-illustrated-room-spring/night-off-061625fb.avif',
		},
	],
	lamps: { on: ['17:00', '18:30'], off: ['05:00', '06:30'] },
	seat_lights: [
		{
			seat_id: 1,
			kind: 'warm',
			image:
				'/images/rooms/member-illustrated-room-spring/warm-01-24162122.avif',
			x: 8,
			y: 141,
			width: 145,
			height: 601,
		},
		{
			seat_id: 1,
			kind: 'light',
			image:
				'/images/rooms/member-illustrated-room-spring/light-01-3ba1b327.avif',
			x: 0,
			y: 56,
			width: 306,
			height: 807,
		},
		{
			seat_id: 2,
			kind: 'warm',
			image:
				'/images/rooms/member-illustrated-room-spring/warm-02-40667513.avif',
			x: 301,
			y: 87,
			width: 259,
			height: 644,
		},
		{
			seat_id: 2,
			kind: 'light',
			image:
				'/images/rooms/member-illustrated-room-spring/light-02-1786376a.avif',
			x: 122,
			y: 32,
			width: 565,
			height: 797,
		},
		{
			seat_id: 3,
			kind: 'warm',
			image:
				'/images/rooms/member-illustrated-room-spring/warm-03-7b1a2f55.avif',
			x: 586,
			y: 192,
			width: 170,
			height: 565,
		},
		{
			seat_id: 3,
			kind: 'light',
			image:
				'/images/rooms/member-illustrated-room-spring/light-03-15a93ae8.avif',
			x: 401,
			y: 85,
			width: 526,
			height: 771,
		},
		{
			seat_id: 4,
			kind: 'warm',
			image:
				'/images/rooms/member-illustrated-room-spring/warm-04-811b8f48.avif',
			x: 899,
			y: 219,
			width: 177,
			height: 527,
		},
		{
			seat_id: 4,
			kind: 'light',
			image:
				'/images/rooms/member-illustrated-room-spring/light-04-a1155d4d.avif',
			x: 736,
			y: 89,
			width: 441,
			height: 774,
		},
		{
			seat_id: 5,
			kind: 'warm',
			image:
				'/images/rooms/member-illustrated-room-spring/warm-05-21c73941.avif',
			x: 1233,
			y: 225,
			width: 227,
			height: 524,
		},
		{
			seat_id: 5,
			kind: 'light',
			image:
				'/images/rooms/member-illustrated-room-spring/light-05-dc9611a2.avif',
			x: 1050,
			y: 110,
			width: 470,
			height: 738,
		},
	],
	seats: [
		{ id: 1, x: 19, y: 840, rotate: 0 },
		{ id: 2, x: 296, y: 840, rotate: 0 },
		{ id: 3, x: 601, y: 840, rotate: 0 },
		{ id: 4, x: 916, y: 840, rotate: 0 },
		{ id: 5, x: 1242, y: 840, rotate: 0 },
	],
}
