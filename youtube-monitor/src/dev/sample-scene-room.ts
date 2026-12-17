import type { RoomLayout, RoomScene } from '../types/room-layout'

const ROOM = { width: 1520, height: 1000 }
const CARD = { width: 230, height: 150 }
const LIGHT = { width: 420, height: 420 }

const svg = (width: number, height: number, content: string): string =>
	`data:image/svg+xml,${encodeURIComponent(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}">${content}</svg>`,
	)}`

/** 席ごとの机の左上。席札は机の手前に置く。 */
const desks = [250, 890].flatMap((x) => [80, 540].map((y) => ({ x, y })))

/** 壁と床と机だけの、架空の部屋 */
const drawRoom = (wall: string, floor: string, desk: string): string =>
	svg(
		ROOM.width,
		ROOM.height,
		`<rect width="1520" height="1000" fill="${floor}"/><rect width="1520" height="60" fill="${wall}"/>${desks
			.map(
				({ x, y }) =>
					`<rect x="${x}" y="${y}" width="380" height="170" rx="12" fill="${desk}"/>`,
			)
			.join('')}`,
	)

const drawLight = (color: string): string =>
	svg(
		LIGHT.width,
		LIGHT.height,
		`<defs><radialGradient id="g"><stop stop-color="${color}"/><stop offset="1"/></radialGradient></defs><rect width="420" height="420" fill="url(#g)"/>`,
	)

const night = drawRoom('#23264a', '#1b1d33', '#34304a')

const scene: RoomScene = {
	frames: [
		{ at: '04:40', image: night },
		{ at: '05:45', image: drawRoom('#b9a5c8', '#8f86a3', '#a98f95') },
		{ at: '10:30', image: drawRoom('#f4efe2', '#d9c9a8', '#b98d5e') },
		{ at: '17:15', image: drawRoom('#f3b98a', '#c08f70', '#a0663f') },
		{ at: '18:15', image: drawRoom('#7a6296', '#544766', '#5f4658') },
		{ at: '19:30', image: night },
	],
	lamps: { on: ['17:00', '18:30'], off: ['05:00', '06:30'] },
	seat_lights: desks.flatMap(({ x, y }, index) =>
		[
			{ kind: 'warm' as const, image: drawLight(`#5a2a0${index}`) },
			{ kind: 'light' as const, image: drawLight(`#b08a5${index}`) },
		].map((light) => ({
			...light,
			seat_id: index + 1,
			x: x - 20,
			y: Math.max(0, y - 125),
			...LIGHT,
		})),
	),
	seats: desks.map(({ x, y }, index) => ({
		id: index + 1,
		x: x + 75,
		y: y + 190,
		rotate: 0,
	})),
}

/** 3Dで描いた部屋の動きを、実際の絵なしで確かめるための架空の部屋 */
export const sampleSceneRoom: RoomLayout = {
	floor_image: '',
	scene,
	font_size_ratio: 0.017,
	room_shape: ROOM,
	seat_shape: CARD,
	partition_shapes: [],
	seats: desks.map((desk, index) => ({ id: index + 1, ...desk, rotate: 0 })),
	partitions: [],
}
