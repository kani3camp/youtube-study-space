import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import {
	mkdir,
	readdir,
	readFile,
	realpath,
	rename,
	rm,
	writeFile,
} from 'node:fs/promises'
import { createRequire, registerHooks } from 'node:module'
import path from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { seatLightFade } from '../src/lib/seat-light-fade.ts'

const USAGE = `使い方: node scripts/import-room-scene.mjs <部屋の定義のファイル名（.ts を除く）> <書き出しのフォルダー>
例: node scripts/import-room-scene.mjs example-room ~/exports/example

書き出しのフォルダーには assets/lights.json（席の灯り）と hours/hours.json（時刻ごとの絵）、そこに書かれた画像が必要です。`

const layoutNamePattern = /^[a-z0-9]+(?:-[a-z0-9]+)*$/
const imageNamePattern = /^([A-Za-z0-9_-]+)\.(avif|webp|png|jpg)$/
const clockTimePattern = /^(?:[01]\d|2[0-3]):[0-5]\d$/
const lightKinds = ['warm', 'light']

const monitorDir = path.resolve(
	path.dirname(fileURLToPath(import.meta.url)),
	'..',
)

const assert = (condition, message) => {
	if (!condition) {
		throw new Error(message)
	}
}

/** src の TypeScript を読み込む。src の中では、import の拡張子 .ts を省いている。 */
const importSource = async (filePath) => {
	const hooks = registerHooks({
		resolve: (specifier, context, nextResolve) => {
			try {
				return nextResolve(specifier, context)
			} catch (error) {
				if (
					error.code !== 'ERR_MODULE_NOT_FOUND' ||
					!specifier.startsWith('.')
				) {
					throw error
				}
				return nextResolve(`${specifier}.ts`, context)
			}
		},
	})
	try {
		return await import(pathToFileURL(filePath).href)
	} finally {
		hooks.deregister()
	}
}

/**
 * 部屋の定義を読む。絵に書かれた部屋のIDが、その定義を指すことも確かめる。
 * 席の数が同じ部屋どうしは、席を比べても取り違えに気づけないため。
 */
const readLayout = async (rootDir, layoutName, roomId) => {
	const roomsDir = path.join(rootDir, 'src/rooms')
	const layoutPath = path.join(roomsDir, 'layouts', `${layoutName}.ts`)
	const layoutNames = (await readdir(path.dirname(layoutPath))).map(
		(file) => path.parse(file).name,
	)
	assert(
		layoutNames.includes(layoutName),
		`部屋の定義のファイルがありません: ${layoutPath}（src/rooms/room-registry.ts の import で確認してください）`,
	)
	const layout = Object.values(await importSource(layoutPath)).find((value) =>
		Array.isArray(value?.seats),
	)
	assert(layout, `部屋の定義が見つかりません: ${layoutPath}`)

	const { roomRegistry } = await importSource(
		path.join(roomsDir, 'room-registry.ts'),
	)
	const expectedIds = Object.keys(roomRegistry).filter(
		(id) => roomRegistry[id].layout === layout,
	)
	assert(
		expectedIds.includes(roomId),
		`部屋が違います: 絵 ${roomId} / 定義 ${expectedIds.join(', ') || '（room-registry.ts に未登録）'}`,
	)
	return layout
}

/**
 * 絵の席を、部屋の定義の席と番号で対応させる。位置は、机の上に席札が載るよう絵に合わせる。
 * 席の数と番号は席数の制御に使うため、絵に合わせて変えない。
 */
const collectSeats = (source, layout) => {
	const { room_shape, seat_shape } = layout
	for (const [name, actual, expected] of [
		['部屋', source.size, room_shape],
		['席札', source.card, seat_shape],
	]) {
		assert(
			actual?.[0] === expected.width && actual?.[1] === expected.height,
			`${name}の大きさが違います: 絵 ${actual?.join('x')} / 定義 ${expected.width}x${expected.height}`,
		)
	}
	const describeIds = (ids) =>
		ids
			.map(Number)
			.sort((a, b) => a - b)
			.join(', ')
	const sourceIds = describeIds(Object.keys(source.seats ?? {}))
	const layoutIds = describeIds(layout.seats.map(({ id }) => id))
	assert(
		sourceIds === layoutIds,
		`席の番号が違います。\n絵:   ${sourceIds}\n定義: ${layoutIds}`,
	)
	return layout.seats.map(({ id, rotate }) => {
		const [x, y] = source.seats[id]
		assert(
			x >= 0 &&
				y >= 0 &&
				x + seat_shape.width <= room_shape.width &&
				y + seat_shape.height <= room_shape.height,
			`席が部屋からはみ出しています: ${id}`,
		)
		return { id, x, y, rotate }
	})
}

const assertSupportedComposition = (source) => {
	assert(
		source.blend === 'screen',
		`対応していない重ね方です: ${source.blend}（screen だけに対応）`,
	)
	for (const kind of lightKinds) {
		assert(
			JSON.stringify(source.fade?.[kind]) ===
				JSON.stringify(seatLightFade[kind]),
			`灯りの速さ（fade.${kind}）が配信画面と違います。絵を描き出す側か、src/lib/seat-light-fade.ts を見直してください。`,
		)
	}
}

const collectSeatLights = (source) => {
	const [roomWidth, roomHeight] = source.size
	for (const seatId of Object.keys(source.seats)) {
		const kinds = (source.lights?.[seatId] ?? []).map(({ kind }) => kind)
		assert(kinds.length > 0, `灯りのない席があります: ${seatId}`)
		assert(
			new Set(kinds).size === kinds.length,
			`1つの席に、同じ種類の灯りが2つ以上あります: 席 ${seatId}（${kinds.join(', ')}）`,
		)
	}
	return Object.entries(source.lights ?? {})
		.flatMap(([id, lights]) =>
			lights.map((light) => ({ ...light, seatId: Number(id) })),
		)
		.map((light) => {
			const { seatId, kind, file, x, y, w, h } = light
			assert(
				Object.hasOwn(source.seats, seatId),
				`灯りに対応する席がありません: ${seatId}`,
			)
			assert(lightKinds.includes(kind), `灯りの種類が違います: ${kind}`)
			assert(
				[x, y, w, h].every(Number.isInteger) &&
					x >= 0 &&
					y >= 0 &&
					w > 0 &&
					h > 0 &&
					x + w <= roomWidth &&
					y + h <= roomHeight,
				`灯りが部屋からはみ出しています: ${file}`,
			)
			return light
		})
		.sort(
			(a, b) =>
				a.seatId - b.seatId ||
				lightKinds.indexOf(a.kind) - lightKinds.indexOf(b.kind),
		)
}

/**
 * 時刻ごとの絵の表（hours.json）を読む。時刻は「HH:MM」なので、文字の順が時刻の順になる。
 * 席の灯りと同じ書き出しの昼と夜の絵（lights.json の day と night）をつなぐ物だけを認め、
 * 別の部屋や前の版との取り違えを防ぐ。hours.json には部屋のIDがない。
 */
const readHours = async (exportDir, { dayPath, nightPath }) => {
	const hoursDir = path.join(exportDir, 'hours')
	const {
		frames,
		lamps,
		lamp_day = 0,
	} = JSON.parse(
		await readExportedFile(
			exportDir,
			path.join(hoursDir, 'hours.json'),
			'utf8',
		),
	)
	assert(
		Array.isArray(frames) && frames.length >= 2,
		'時刻ごとの絵が2枚以上ありません。',
	)
	const times = frames.map(({ at }) => at)
	assert(
		times.every(
			(at, index) =>
				clockTimePattern.test(at) && (index === 0 || times[index - 1] < at),
		),
		`絵の時刻が、HH:MM の早い順になっていません: ${times.join(', ')}`,
	)
	const [onStart, onEnd, offStart, offEnd] = lamps ?? []
	assert(
		lamps?.length === 4 &&
			lamps.every((time) => clockTimePattern.test(time)) &&
			offStart < offEnd &&
			offEnd < onStart &&
			onStart < onEnd,
		`席の灯りの時刻（lamps）が正しくありません: ${lamps?.join(', ') ?? 'なし'}
[点灯開始, 完全点灯, 消灯開始, 完全消灯] の順に HH:MM で書き、同じ日の中で 消灯開始 < 完全消灯 < 点灯開始 < 完全点灯 にしてください。`,
	)
	assert(
		lamp_day === 0,
		`日中に席の灯りをつける絵には対応していません（lamp_day: ${lamp_day}）。`,
	)
	const hourFrames = frames.map(({ at, file }) => {
		const filePath = path.resolve(hoursDir, file)
		const isDayOrNight = filePath === dayPath || filePath === nightPath
		assert(
			isDayOrNight || path.dirname(filePath) === path.resolve(hoursDir),
			`時刻ごとの絵が、席の灯りと同じ書き出しの昼・夜の絵でも、hours フォルダーの絵でもありません: ${file}`,
		)
		// 灯りが消えている時間帯だけを昼とする。
		const isDaytime = offEnd <= at && at <= onStart
		assert(
			!isDayOrNight || (filePath === dayPath) === isDaytime,
			`灯りが消えている ${offEnd}〜${onStart} には昼の絵、それ以外の時刻には夜の絵を使ってください: ${at} に${isDaytime ? '夜' : '昼'}の絵（${file}）があります`,
		)
		return { at, filePath }
	})
	for (const [name, imagePath] of [
		['昼', dayPath],
		['夜', nightPath],
	]) {
		assert(
			hourFrames.some(({ filePath }) => filePath === imagePath),
			`hours.json に、席の灯りと同じ書き出しの${name}の絵がありません: ${path.basename(imagePath)}`,
		)
	}
	return {
		frames: hourFrames,
		lamps: { on: [onStart, onEnd], off: [offStart, offEnd] },
	}
}

/**
 * 書き出しのファイルを読む。フォルダーの外の非公開のファイルを公開用の画像として
 * 取り込まないよう、外を指すシンボリックリンクは拒否する。
 */
const readExportedFile = async (exportDir, filePath, encoding) => {
	const realPath = await realpath(filePath)
	assert(
		realPath.startsWith(`${await realpath(exportDir)}${path.sep}`),
		`書き出しのフォルダーの外を指すリンクは取り込めません: ${filePath}`,
	)
	return readFile(realPath, encoding)
}

/** 取り込んだ後の pnpm check が通るよう、リポジトリの設定で整形する。 */
const formatSource = (source) =>
	execFileSync(
		process.execPath,
		[
			createRequire(import.meta.url).resolve('@biomejs/biome/bin/biome'),
			'format',
			'--stdin-file-path=src/rooms/scenes/scene.ts',
		],
		{ cwd: monitorDir, input: source, encoding: 'utf8' },
	)

/** 書きかけのファイルが正しい名前で残らないよう、別の名前で書き終えてから置き換える。 */
const replaceFile = async (filePath, content) => {
	const temporaryPath = `${filePath}.${process.pid}.tmp`
	try {
		await writeFile(temporaryPath, content)
		await rename(temporaryPath, filePath)
	} catch (error) {
		await rm(temporaryPath, { force: true })
		throw error
	}
}

const renderScene = ({
	frames,
	lamps: { on, off },
	lights,
	seats,
}) => `import type { RoomScene } from '../../types/room-layout'

// scripts/import-room-scene.mjs が書き出すファイル。手で直さず、取り込み直す。
export const scene: RoomScene = {
	frames: [
${frames
	.map(
		({ at, image }) => `		{
			at: '${at}',
			image: '${image}',
		},`,
	)
	.join('\n')}
	],
	lamps: { on: ['${on.join("', '")}'], off: ['${off.join("', '")}'] },
	seat_lights: [
${lights
	.map(
		({ seatId, kind, image, x, y, w, h }) => `		{
			seat_id: ${seatId},
			kind: '${kind}',
			image: '${image}',
			x: ${x},
			y: ${y},
			width: ${w},
			height: ${h},
		},`,
	)
	.join('\n')}
	],
	seats: [
${seats.map(({ id, x, y, rotate }) => `		{ id: ${id}, x: ${x}, y: ${y}, rotate: ${rotate} },`).join('\n')}
	],
}
`

/**
 * 書き出した絵を public/images/rooms/<定義のファイル名>/ へ置き、シーン定義を
 * src/rooms/scenes/<定義のファイル名>.ts へ書く。画像名には内容のハッシュを付ける。
 */
export const importRoomScene = async ({ layoutName, exportDir, rootDir }) => {
	assert(
		!layoutName.endsWith('.ts'),
		`拡張子 .ts を除いたファイル名を指定してください: ${path.parse(layoutName).name}`,
	)
	assert(
		layoutNamePattern.test(layoutName),
		`部屋の定義のファイル名が正しくありません: ${layoutName}`,
	)
	const assetsDir = path.join(exportDir, 'assets')
	const source = JSON.parse(
		await readExportedFile(
			exportDir,
			path.join(assetsDir, 'lights.json'),
			'utf8',
		),
	)
	assertSupportedComposition(source)
	const seats = collectSeats(
		source,
		await readLayout(rootDir, layoutName, source.room),
	)
	assert(source.day, '昼の絵がありません。昼も描いてから取り込んでください。')
	const inAssetsDir = (file) => {
		assert(imageNamePattern.test(file), `画像の名前が正しくありません: ${file}`)
		return path.resolve(assetsDir, file)
	}
	const seatLights = collectSeatLights(source).map((light) => ({
		...light,
		filePath: inAssetsDir(light.file),
	}))
	const { frames, lamps } = await readHours(exportDir, {
		dayPath: inAssetsDir(source.day),
		nightPath: inAssetsDir(source.night),
	})

	// 置く前に全部を読み、途中で失敗したときに一部だけが入れ替わることを防ぐ。
	const images = new Map()
	for (const { filePath } of [...frames, ...seatLights]) {
		const file = path.basename(filePath)
		const match = imageNamePattern.exec(file)
		assert(match, `画像の名前が正しくありません: ${file}`)
		const content = await readExportedFile(exportDir, filePath)
		assert(content.length > 0, `画像が空です: ${file}`)
		const hash = createHash('sha256').update(content).digest('hex').slice(0, 8)
		images.set(filePath, { name: `${match[1]}-${hash}.${match[2]}`, content })
	}

	const withUrl = (item) => ({
		...item,
		image: `/images/rooms/${layoutName}/${images.get(item.filePath).name}`,
	})
	const sceneSource = formatSource(
		renderScene({
			frames: frames.map(withUrl),
			lamps,
			lights: seatLights.map(withUrl),
			seats,
		}),
	)

	const imageDir = path.join(rootDir, 'public/images/rooms', layoutName)
	await mkdir(imageDir, { recursive: true })
	for (const { name, content } of images.values()) {
		await replaceFile(path.join(imageDir, name), content)
	}

	const scenePath = path.join(rootDir, 'src/rooms/scenes', `${layoutName}.ts`)
	await mkdir(path.dirname(scenePath), { recursive: true })
	// シーン定義は最後に置き換え、まだ置いていない画像を指さないようにする。
	await replaceFile(scenePath, sceneSource)

	const currentNames = new Set([...images.values()].map(({ name }) => name))
	const unusedImages = (await readdir(imageDir))
		.filter((name) => !currentNames.has(name))
		.sort()
	return { imageDir, scenePath, numImages: images.size, unusedImages }
}

const main = async () => {
	const [layoutName, exportDir, ...rest] = process.argv.slice(2)
	if (!layoutName || !exportDir || rest.length > 0) {
		console.error(USAGE)
		process.exitCode = 1
		return
	}
	const result = await importRoomScene({
		layoutName,
		exportDir,
		rootDir: monitorDir,
	})
	console.log(`画像 ${result.numImages}枚: ${result.imageDir}`)
	console.log(`シーン定義: ${result.scenePath}`)
	if (result.unusedImages.length > 0) {
		// 動いている配信画面が前の画像を使っていることがあるため、ここでは消さない。
		console.log(
			`取り込んだシーン定義では使わない画像（配信画面を更新した後に消せます）:\n${result.unusedImages.map((name) => `  ${name}`).join('\n')}`,
		)
	}
}

const invokedPath = process.argv[1] ? path.resolve(process.argv[1]) : ''
if (invokedPath === fileURLToPath(import.meta.url)) {
	await main().catch((error) => {
		console.error(`取り込みに失敗しました: ${error.message}`)
		process.exitCode = 1
	})
}
