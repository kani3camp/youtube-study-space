import {
	getContrastRatio,
	interpolateColors,
	type RgbaColor,
	rgba,
} from './color-contrast'
import {
	bridgeInks,
	bridgeSurfaces,
	getMonitorLook,
	type MonitorInkName,
	type MonitorInks,
	type MonitorLook,
	type MonitorSurfaceName,
	type MonitorSurfaces,
	monitorLooks,
	monitorPalettes,
} from './monitor-palette'
import type { TextTone } from './time-theme'

const fromHex = (hex: string): RgbaColor => {
	expect(hex).toMatch(/^#[0-9A-F]{6}$/)
	const channel = (start: number) =>
		Number.parseInt(hex.slice(start, start + 2), 16)
	return rgba(channel(1), channel(3), channel(5))
}

/** 日付と時計の下端は、空のグラデーション（高さ440px）の上から80pxまでに収まる。 */
const CLOCK_GRADIENT_END = 80 / 440

type TextPlacement = {
	ink: MonitorInkName
	surfaces: (surfaces: MonitorSurfaces) => RgbaColor[]
}

const on =
	(...names: MonitorSurfaceName[]): TextPlacement['surfaces'] =>
	(surfaces) =>
		names.map((name) => fromHex(surfaces[name]))

const clockArea: TextPlacement['surfaces'] = ({ sky, haze }) => [
	fromHex(sky),
	interpolateColors(fromHex(sky), fromHex(haze), CLOCK_GRADIENT_END),
]

/** 配信画面で文字とアイコンが載る面の組み合わせ */
const textPlacements: TextPlacement[] = [
	{ ink: 'ink', surfaces: on('ground', 'surface') },
	{ ink: 'ink', surfaces: clockArea },
	{ ink: 'inkSub', surfaces: on('ground', 'surface', 'tint') },
	{ ink: 'inkSub', surfaces: clockArea },
	{ ink: 'command', surfaces: on('ground', 'surface', 'tint') },
	{ ink: 'work', surfaces: on('surface') },
	{ ink: 'break', surfaces: on('surface') },
	{ ink: 'task', surfaces: on('card') },
	{ ink: 'name', surfaces: on('card') },
	{ ink: 'breakInk', surfaces: on('breakCard') },
	{ ink: 'vacantInk', surfaces: on('vacantCard') },
	{ ink: 'sceneVacantInk', surfaces: on('sceneVacantCard') },
	{ ink: 'icon', surfaces: on('ground') },
]

const expectReadable = (
	inks: MonitorInks,
	surfaces: MonitorSurfaces,
	minimum: number,
) => {
	for (const placement of textPlacements) {
		for (const surface of placement.surfaces(surfaces)) {
			expect(
				getContrastRatio(fromHex(inks[placement.ink]), surface),
				`${placement.ink} on ${JSON.stringify(surface)}`,
			).toBeGreaterThanOrEqual(minimum)
		}
	}
	expect(
		getContrastRatio(fromHex(inks.commandInk), fromHex(inks.command)),
		'commandInk on command',
	).toBeGreaterThanOrEqual(4.5)
}

const expectReadableDuringTransition = (
	from: MonitorSurfaces,
	to: MonitorSurfaces,
	inks: MonitorInks,
) => {
	for (let step = 0; step <= 20; step++) {
		for (const placement of textPlacements) {
			const starts = placement.surfaces(from)
			const ends = placement.surfaces(to)
			for (const [index, start] of starts.entries()) {
				expect(
					getContrastRatio(
						fromHex(inks[placement.ink]),
						interpolateColors(start, ends[index], step / 20),
					),
					`${placement.ink} at step ${step}`,
				).toBeGreaterThanOrEqual(3)
			}
		}
	}
}

describe('monitor palette', () => {
	test.each(monitorLooks)('%s: every text is at least 4.5:1', (look) => {
		const { inks, surfaces } = monitorPalettes[look]
		expectReadable(inks, surfaces, 4.5)
	})

	test.each<[MonitorLook, MonitorLook]>([
		['day', 'dawn'],
		['day', 'twilightDark'],
		['dawn', 'day'],
		['day', 'sunset'],
		['sunset', 'twilightDark'],
		['twilightLight', 'night'],
		['night', 'midnight'],
	])('%s → %s: text stays at least 3:1 while surfaces fade', (from, to) => {
		expectReadableDuringTransition(
			monitorPalettes[from].surfaces,
			monitorPalettes[to].surfaces,
			monitorPalettes[to].inks,
		)
	})

	// 時刻が飛んだときは、隣り合わない見た目へも直接切り替わる。
	const darkTextLooks = ['dawn', 'day', 'sunset', 'twilightDark'] as const
	const lightTextLooks = ['twilightLight', 'night', 'midnight'] as const
	test.each(
		darkTextLooks.flatMap((dark) =>
			lightTextLooks.flatMap(
				(light): [MonitorLook, MonitorLook, TextTone][] => [
					[dark, light, 'light'],
					[light, dark, 'dark'],
				],
			),
		),
	)('%s → %s: text stays readable while its tone flips', (from, to, toTone) => {
		const fromTone = toTone === 'dark' ? 'light' : 'dark'
		// 途中の面が表示されている間、文字の明暗は切り替え前のままなので、
		// twilight では行き先と反対側の見た目の色が残る。
		const oppositeTwilight: Partial<Record<MonitorLook, MonitorLook>> = {
			twilightLight: 'twilightDark',
			twilightDark: 'twilightLight',
		}
		const bridgeLook = oppositeTwilight[to] ?? to
		const bridge = {
			...monitorPalettes[bridgeLook].surfaces,
			...bridgeSurfaces,
		}

		expectReadableDuringTransition(
			monitorPalettes[from].surfaces,
			bridge,
			bridgeInks[fromTone],
		)
		expectReadable(bridgeInks[fromTone], bridge, 4.5)
		expectReadable(bridgeInks[toTone], bridge, 4.5)
		expectReadableDuringTransition(
			bridge,
			monitorPalettes[to].surfaces,
			bridgeInks[toTone],
		)
	})

	test('twilight is split into two looks by text tone', () => {
		expect(getMonitorLook('twilight', 'dark')).toBe('twilightDark')
		expect(getMonitorLook('twilight', 'light')).toBe('twilightLight')
		expect(getMonitorLook('night', 'light')).toBe('night')
	})

	// 薄暮の後半だけは例外。白い文字のまま夜の暗い空席へ移れるよう、先に空席を暗くする。
	test.each(['dawn', 'day', 'sunset', 'twilightDark'] as const)(
		'%s: vacant seats look the same in rooms drawn in 3D',
		(look) => {
			const { surfaces, inks } = monitorPalettes[look]
			expect(surfaces.sceneVacantCard).toBe(surfaces.vacantCard)
			expect(inks.sceneVacantInk).toBe(inks.vacantInk)
		},
	)
})
