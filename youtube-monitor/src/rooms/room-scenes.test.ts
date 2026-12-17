import { sampleSceneRoom } from '../dev/sample-scene-room'
import { toMinuteOfDay } from '../lib/daylight'
import type { RoomLayout, RoomScene } from '../types/room-layout'

const layouts = import.meta.glob<Record<string, RoomLayout>>('./layouts/*.ts', {
	eager: true,
})

/** 見本と、取り込み済みのすべての絵。部屋の定義がまだ使っていない絵も含む。 */
const scenes = [
	{ name: 'sample', scene: sampleSceneRoom.scene, layout: sampleSceneRoom },
	...Object.entries(
		import.meta.glob<{ scene: RoomScene }>('./scenes/*.ts', { eager: true }),
	).map(([filePath, { scene }]) => ({
		name: filePath,
		scene,
		layout: Object.values(
			layouts[filePath.replace('/scenes/', '/layouts/')],
		)[0],
	})),
].map(({ name, scene, layout }) => {
	if (!scene) {
		throw new Error(`scene not found: ${name}`)
	}
	return { name, scene, layout }
})

describe('scenes of rooms drawn in 3D', () => {
	// 席数の計算と席の割り当ては、部屋の定義の席を使う。絵が変えてよいのは位置だけ。
	test.each(scenes)(
		'$name: has the same seats as the room',
		({ scene, layout }) => {
			expect(scene.seats.map(({ id }) => id)).toEqual(
				layout.seats.map(({ id }) => id),
			)
		},
	)

	test.each(scenes)(
		'$name: every seat has a light, and seats and lights stay inside the room',
		({ scene, layout: { room_shape, seat_shape } }) => {
			expect([
				...new Set(scene.seat_lights.map(({ seat_id }) => seat_id)),
			]).toEqual(scene.seats.map(({ id }) => id))
			for (const { x, y, width, height } of [
				...scene.seat_lights,
				...scene.seats.map((seat) => ({ ...seat, ...seat_shape })),
			]) {
				expect(x).toBeGreaterThanOrEqual(0)
				expect(y).toBeGreaterThanOrEqual(0)
				expect(x + width).toBeLessThanOrEqual(room_shape.width)
				expect(y + height).toBeLessThanOrEqual(room_shape.height)
			}
		},
	)

	test.each(scenes)(
		'$name: the images are in the order of the day',
		({ scene }) => {
			const minutes = scene.frames.map(({ at }) => toMinuteOfDay(at))
			expect(minutes).toEqual([...new Set(minutes)].sort((a, b) => a - b))
		},
	)
})
