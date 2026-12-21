import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import {
	access,
	mkdir,
	mkdtemp,
	readdir,
	readFile,
	rename,
	rm,
	symlink,
	writeFile,
} from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'
import test from 'node:test'
import { pathToFileURL } from 'node:url'
import { importRoomScene } from './import-room-scene.mjs'

const lightsJson = {
	room: 'testRoom',
	size: [1520, 1000],
	card: [140.0, 100.0],
	seats: { 1: [100, 200], 2: [420, 210] },
	night: 'night-off.avif',
	day: 'day.avif',
	blend: 'screen',
	fade: {
		warm: { on: [0, 1.0], off: [2.5, 3.5] },
		light: { on: [0.35, 2.65], off: [0, 5.0] },
	},
	lights: {
		1: [{ x: 0, y: 10, w: 300, h: 200, kind: 'light', file: 'light-01.avif' }],
		2: [
			{ x: 380, y: 0, w: 400, h: 300, kind: 'light', file: 'light-02.avif' },
			{ x: 390, y: 20, w: 90, h: 80, kind: 'warm', file: 'warm-02.avif' },
		],
	},
}
const hoursJson = {
	frames: [
		{ at: '04:40', file: '../assets/night-off.avif' },
		{ at: '10:30', file: '../assets/day.avif' },
		{ at: '17:15', file: 'hour-1715.avif' },
		{ at: '19:30', file: '../assets/night-off.avif' },
	],
	lamps: ['17:00', '18:30', '05:00', '06:30'],
	lamp_day: 0,
}
const imageFiles = [
	'day.avif',
	'night-off.avif',
	'light-01.avif',
	'light-02.avif',
	'warm-02.avif',
]

const withFixture = async (run, layoutName = 'test-room') => {
	const rootDir = await mkdtemp(path.join(os.tmpdir(), 'import-room-scene-'))
	const exportDir = path.join(rootDir, 'export')
	const sourceDir = path.join(exportDir, 'assets')
	const hoursDir = path.join(exportDir, 'hours')
	const imageDir = path.join(rootDir, 'public/images/rooms', layoutName)
	const scenePath = path.join(rootDir, 'src/rooms/scenes', `${layoutName}.ts`)
	try {
		await mkdir(sourceDir, { recursive: true })
		await mkdir(hoursDir, { recursive: true })
		await writeFile(path.join(hoursDir, 'hour-1715.avif'), 'sunset')
		await mkdir(path.join(rootDir, 'src/rooms/layouts'), { recursive: true })
		await writeFile(
			path.join(rootDir, 'src/rooms/layouts', `${layoutName}.ts`),
			`export const TestRoom = {
				room_shape: { width: 1520, height: 1000 },
				seat_shape: { width: 140, height: 100 },
				seats: [{ id: 1, x: 100, y: 200, rotate: 0 }, { id: 2, x: 400, y: 200, rotate: 0 }],
			}`,
		)
		// 席がまったく同じ、別の部屋も登録しておく。
		await writeFile(
			path.join(rootDir, 'src/rooms/room-registry.ts'),
			`import { TestRoom } from './layouts/${layoutName}'
			export const roomRegistry = {
				testRoom: { layout: TestRoom },
				twinRoom: { layout: { ...TestRoom } },
			}`,
		)
		for (const file of imageFiles) {
			await writeFile(path.join(sourceDir, file), `image of ${file}`)
		}
		await run({
			rootDir,
			exportDir,
			imageDir,
			scenePath,
			writeSource: (file, content) =>
				writeFile(path.join(sourceDir, file), content),
			/** 書き出しのファイルを、フォルダーの外にある同じ内容のファイルへのリンクに替える。 */
			linkOutside: async (file) => {
				const filePath = path.join(exportDir, file)
				const outsidePath = path.join(rootDir, 'outside')
				await rename(filePath, outsidePath)
				await symlink(outsidePath, filePath)
			},
			importRoom: async ({
				lights = lightsJson,
				hours = hoursJson,
				beforeImport = () => undefined,
			} = {}) => {
				await writeFile(
					path.join(sourceDir, 'lights.json'),
					JSON.stringify(lights),
				)
				await writeFile(
					path.join(hoursDir, 'hours.json'),
					JSON.stringify(hours),
				)
				await beforeImport()
				return importRoomScene({ layoutName, exportDir, rootDir })
			},
		})
	} finally {
		await rm(rootDir, { recursive: true, force: true })
	}
}

test('places the images and writes the values that point to them', async () => {
	await withFixture(async ({ imageDir, scenePath, importRoom }) => {
		await importRoom()

		const { scene } = await import(pathToFileURL(scenePath).href)
		const frames = scene.frames.map(({ at, image }) => [at, image])
		const lights = scene.seat_lights.map(({ image }) => image)
		const withoutHash = (image) => image.replace(/-[0-9a-f]{8}\.avif$/, '')
		const url = (name) => `/images/rooms/test-room/${name}`
		assert.deepEqual(
			frames.map(([at, image]) => [at, withoutHash(image)]),
			[
				['04:40', url('night-off')],
				['10:30', url('day')],
				['17:15', url('hour-1715')],
				['19:30', url('night-off')],
			],
		)
		assert.deepEqual(
			lights.map(withoutHash),
			['light-01', 'warm-02', 'light-02'].map(url),
		)
		assert.deepEqual(
			(await readdir(imageDir)).sort(),
			[...new Set([...frames.map(([, image]) => image), ...lights])]
				.map((image) => path.basename(image))
				.sort(),
		)
		assert.deepEqual(scene.lamps, {
			on: ['17:00', '18:30'],
			off: ['05:00', '06:30'],
		})
		assert.deepEqual(scene.seat_lights[1], {
			seat_id: 2,
			kind: 'warm',
			image: lights[1],
			x: 390,
			y: 20,
			width: 90,
			height: 80,
		})
		// 席の番号は定義のまま、位置は絵に合わせる。
		assert.deepEqual(scene.seats, [
			{ id: 1, x: 100, y: 200, rotate: 0 },
			{ id: 2, x: 420, y: 210, rotate: 0 },
		])
	})
})

test('renames only the images whose content changed and keeps the previous ones', async () => {
	await withFixture(async ({ imageDir, writeSource, importRoom }) => {
		await importRoom()
		const before = await readdir(imageDir)
		await writeSource('light-01.avif', 'redrawn')

		const { unusedImages } = await importRoom()
		const after = await readdir(imageDir)
		assert.equal(after.length, before.length + 1)
		assert.deepEqual(
			unusedImages,
			before.filter((name) => name.startsWith('light-01-')),
		)
	})
})

test('keeps the previous definition and leaves no partial file when an image cannot be placed', async () => {
	await withFixture(
		async ({ imageDir, scenePath, writeSource, importRoom }) => {
			await importRoom()
			const before = await readFile(scenePath, 'utf8')
			const content = 'redrawn'
			await writeSource('light-01.avif', content)
			const hash = createHash('sha256')
				.update(content)
				.digest('hex')
				.slice(0, 8)
			// 同じ名前のフォルダーがあると、画像を置けない。
			await mkdir(path.join(imageDir, `light-01-${hash}.avif`))

			await assert.rejects(importRoom())
			assert.equal(await readFile(scenePath, 'utf8'), before)
			const files = [
				...(await readdir(imageDir)),
				...(await readdir(path.dirname(scenePath))),
			]
			assert.deepEqual(
				files.filter((name) => name.endsWith('.tmp')),
				[],
			)
		},
	)
})

test('writes a definition in the format of the repository even for a long room name', async () => {
	await withFixture(async ({ scenePath, importRoom }) => {
		await importRoom()
		const written = await readFile(scenePath, 'utf8')
		const { stdout } = spawnSync(
			'node_modules/.bin/biome',
			['format', '--stdin-file-path=src/rooms/scenes/long-room.ts'],
			{
				cwd: path.resolve(import.meta.dirname, '..'),
				input: written,
				encoding: 'utf8',
			},
		)
		assert.equal(written, stdout)
	}, 'member-illustrated-room-with-a-long-name')
})

for (const file of [
	'assets/lights.json',
	'assets/light-01.avif',
	'hours/hours.json',
	'hours/hour-1715.avif',
]) {
	test(`writes nothing when ${file} is a link to the outside of the export`, async () => {
		await withFixture(
			async ({ imageDir, scenePath, linkOutside, importRoom }) => {
				await assert.rejects(
					importRoom({ beforeImport: () => linkOutside(file) }),
					/フォルダーの外を指すリンクは取り込めません/,
				)
				await assert.rejects(access(imageDir))
				await assert.rejects(access(scenePath))
			},
		)
	})
}

test('accepts an export folder that is itself opened through a link', async () => {
	await withFixture(async ({ exportDir, rootDir, importRoom }) => {
		await importRoom()
		const linkPath = path.join(rootDir, 'link-to-export')
		await symlink(exportDir, linkPath)
		await importRoomScene({
			layoutName: 'test-room',
			exportDir: linkPath,
			rootDir,
		})
	})
})

test('tells to leave out the extension of the room file', async () => {
	await withFixture(async ({ exportDir, rootDir }) => {
		await assert.rejects(
			importRoomScene({ layoutName: 'test-room.ts', exportDir, rootDir }),
			/拡張子 \.ts を除いたファイル名を指定してください: test-room$/,
		)
	})
})

const rejected = [
	{
		name: 'the images belong to another room with the same seats',
		source: { ...lightsJson, room: 'twinRoom' },
		message: /部屋が違います: 絵 twinRoom \/ 定義 testRoom/,
	},
	{
		name: 'a seat has no light',
		source: { ...lightsJson, lights: { ...lightsJson.lights, 1: [] } },
		message: /灯りのない席があります: 1/,
	},
	{
		name: 'a seat has two lights of the same kind',
		source: {
			...lightsJson,
			lights: {
				...lightsJson.lights,
				1: [lightsJson.lights[1][0], lightsJson.lights[1][0]],
			},
		},
		message: /同じ種類の灯りが2つ以上あります: 席 1（light, light）/,
	},
	{
		name: 'a seat is missing',
		source: { ...lightsJson, seats: { 1: [100, 200] } },
		message: /席の番号が違います/,
	},
	{
		name: 'a seat card sticks out of the room',
		source: { ...lightsJson, seats: { 1: [100, 200], 2: [1400, 200] } },
		message: /席が部屋からはみ出しています: 2/,
	},
	{
		name: 'the seat cards have another size',
		source: { ...lightsJson, card: [230, 150] },
		message: /席札の大きさが違います/,
	},
	{
		name: 'the room has another size',
		source: { ...lightsJson, size: [1520, 855] },
		message: /部屋の大きさが違います/,
	},
	{
		name: 'the day image is missing',
		source: { ...lightsJson, day: null },
		message: /昼の絵がありません/,
	},
	{
		name: 'an image points outside the source folder',
		source: { ...lightsJson, night: '../night-off.avif' },
		message: /画像の名前が正しくありません/,
	},
	{
		name: 'an image does not exist',
		source: {
			...lightsJson,
			lights: {
				...lightsJson.lights,
				1: [{ ...lightsJson.lights[1][0], file: 'missing.avif' }],
			},
		},
		message: /ENOENT/,
	},
	{
		name: 'the blend mode is not supported',
		source: { ...lightsJson, blend: 'lighten' },
		message: /対応していない重ね方です/,
	},
	{
		name: 'the lights fade at another speed',
		source: {
			...lightsJson,
			fade: { ...lightsJson.fade, warm: { on: [0, 2], off: [2.5, 3.5] } },
		},
		message: /灯りの速さ（fade\.warm）が配信画面と違います/,
	},
	{
		name: 'a light belongs to no seat',
		source: {
			...lightsJson,
			lights: { ...lightsJson.lights, 3: lightsJson.lights[1] },
		},
		message: /灯りに対応する席がありません: 3/,
	},
	{
		name: 'a light sticks out of the room',
		source: {
			...lightsJson,
			lights: {
				...lightsJson.lights,
				1: [{ ...lightsJson.lights[1][0], x: 1300 }],
			},
		},
		message: /灯りが部屋からはみ出しています/,
	},
]
for (const { name, source, message } of rejected) {
	test(`writes nothing when ${name}`, async () => {
		await withFixture(async ({ imageDir, scenePath, importRoom }) => {
			await assert.rejects(importRoom({ lights: source }), message)
			await assert.rejects(access(imageDir))
			await assert.rejects(access(scenePath))
		})
	})
}

const [firstFrame, ...otherFrames] = hoursJson.frames
const rejectedHours = [
	{
		name: 'the times are not in order',
		hours: { ...hoursJson, frames: [...otherFrames, firstFrame] },
		message: /早い順になっていません/,
	},
	{
		name: 'a time is not a clock time',
		hours: {
			...hoursJson,
			frames: [{ ...firstFrame, at: '4:40' }, ...otherFrames],
		},
		message: /早い順になっていません/,
	},
	{
		name: 'the lamp times are missing',
		hours: { frames: hoursJson.frames },
		message: /席の灯りの時刻.*なし\n\[点灯開始, 完全点灯, 消灯開始, 完全消灯\]/,
	},
	{
		name: 'the seat lights stay on by day',
		hours: { ...hoursJson, lamp_day: 0.35 },
		message: /日中に席の灯りをつける絵には対応していません/,
	},
	{
		name: 'an image comes from another export',
		hours: {
			...hoursJson,
			frames: [
				{ ...firstFrame, file: '../other/night-off.avif' },
				...otherFrames,
			],
		},
		message: /同じ書き出しの昼・夜の絵でも/,
	},
	{
		name: 'an image through the day is another image of the export',
		hours: {
			...hoursJson,
			frames: [
				...hoursJson.frames,
				{ at: '20:00', file: '../assets/light-01.avif' },
			],
		},
		message: /同じ書き出しの昼・夜の絵でも/,
	},
	{
		name: 'the day image of the room is not used',
		hours: {
			...hoursJson,
			frames: hoursJson.frames.map((frame) =>
				frame.at === '10:30' ? { ...frame, file: 'hour-1715.avif' } : frame,
			),
		},
		message: /昼の絵がありません: day\.avif/,
	},
	{
		name: 'the night image of the room is not used',
		hours: {
			...hoursJson,
			frames: hoursJson.frames.filter(({ file }) => !/night/.test(file)),
		},
		message: /夜の絵がありません: night-off\.avif/,
	},
	{
		name: 'the day and night images are swapped',
		hours: {
			...hoursJson,
			frames: hoursJson.frames.map((frame) =>
				frame.at === '10:30'
					? { ...frame, file: '../assets/night-off.avif' }
					: frame,
			),
		},
		message: /06:30〜17:00 には昼の絵.*10:30 に夜の絵/,
	},
	{
		name: 'an image through the day does not exist',
		hours: {
			...hoursJson,
			frames: [...hoursJson.frames, { at: '20:00', file: 'hour-2000.avif' }],
		},
		message: /ENOENT/,
	},
]
for (const { name, hours, message } of rejectedHours) {
	test(`writes nothing when ${name}`, async () => {
		await withFixture(async ({ imageDir, scenePath, importRoom }) => {
			await assert.rejects(importRoom({ hours }), message)
			await assert.rejects(access(imageDir))
			await assert.rejects(access(scenePath))
		})
	})
}
