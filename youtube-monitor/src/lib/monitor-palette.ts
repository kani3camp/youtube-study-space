import type { TextTone, TimeTheme } from './time-theme'

/** 時間帯の面の色が変わりきるまでの秒数 */
export const monitorFadeSeconds = 30

/**
 * 配信画面の面・線・飾りの色。時間帯が変わるときは、この色だけを時間をかけて変える。
 */
export const monitorSurfaceNames = [
	'ground',
	'surface',
	'tint',
	'card',
	'breakCard',
	'vacantCard',
	'sceneVacantCard',
	'sky',
	'haze',
	'cloud',
	'star',
	'twinkle',
	'iconSub',
	'steam',
	'line',
	'track',
	'progressTrack',
	'roomShade',
] as const
export type MonitorSurfaceName = (typeof monitorSurfaceNames)[number]

/**
 * 文字と、文字と同じ扱いをするアイコンの色。中間の明るさで読めなくならないよう、即時に切り替える。
 */
export const monitorInkNames = [
	'ink',
	'inkSub',
	'icon',
	'command',
	'commandInk',
	'work',
	'break',
	'task',
	'name',
	'breakInk',
	'vacantInk',
	'sceneVacantInk',
] as const
export type MonitorInkName = (typeof monitorInkNames)[number]

export type MonitorSurfaces = Record<MonitorSurfaceName, string>
export type MonitorInks = Record<MonitorInkName, string>
export type MonitorPalette = {
	surfaces: MonitorSurfaces
	inks: MonitorInks
}

/** 時間帯ごとの見た目。twilight は文字の明暗で前半と後半に分かれる。 */
export const monitorLooks = [
	'dawn',
	'day',
	'sunset',
	'twilightDark',
	'twilightLight',
	'night',
	'midnight',
] as const
export type MonitorLook = (typeof monitorLooks)[number]

export const monitorPalettes: Readonly<Record<MonitorLook, MonitorPalette>> = {
	dawn: {
		surfaces: {
			ground: '#F3F5FB',
			surface: '#FFFFFF',
			tint: '#E5E4F8',
			card: '#FDFDFC',
			breakCard: '#E1F0E2',
			vacantCard: '#DCCBF4',
			sceneVacantCard: '#DCCBF4',
			sky: '#CFE3F6',
			haze: '#F8D9D6',
			cloud: '#FBEAE7',
			star: '#DE9B45',
			twinkle: '#7F9AD0',
			iconSub: '#BCCBF0',
			steam: '#8F93AE',
			line: 'rgba(40, 60, 130, 0.15)',
			track: '#BFC9E2',
			progressTrack: '#D8DDEA',
			roomShade: 'rgba(190, 212, 245, 0.12)',
		},
		inks: {
			ink: '#28264F',
			inkSub: '#54567A',
			icon: '#4E548F',
			command: '#7A22CF',
			commandInk: '#FFFFFF',
			work: '#24317E',
			break: '#0B6B34',
			task: '#24317E',
			name: '#464650',
			breakInk: '#1F5230',
			vacantInk: '#5A1FA8',
			sceneVacantInk: '#5A1FA8',
		},
	},
	day: {
		surfaces: {
			ground: '#F6F1FA',
			surface: '#FFFFFF',
			tint: '#EADFF5',
			card: '#FFFCF7',
			breakCard: '#E3F0DD',
			vacantCard: '#DCCBF4',
			sceneVacantCard: '#DCCBF4',
			sky: '#EAE0F8',
			haze: '#E1D4F3',
			cloud: '#EFE7F9',
			star: '#D99A3F',
			twinkle: '#A679CC',
			iconSub: '#CDB2EA',
			steam: '#998699',
			line: 'rgba(58, 30, 134, 0.15)',
			track: '#CBBBDF',
			progressTrack: '#DDD6E6',
			roomShade: 'rgba(0, 0, 0, 0)',
		},
		inks: {
			ink: '#2C2150',
			inkSub: '#62577A',
			icon: '#654788',
			command: '#7A22CF',
			commandInk: '#FFFFFF',
			work: '#24317E',
			break: '#0B6B34',
			task: '#24317E',
			name: '#4A4338',
			breakInk: '#1F5230',
			vacantInk: '#5A1FA8',
			sceneVacantInk: '#5A1FA8',
		},
	},
	sunset: {
		surfaces: {
			ground: '#FBEDE4',
			surface: '#FFFAF5',
			tint: '#F3DDE3',
			card: '#FFF8EE',
			breakCard: '#E6EED6',
			vacantCard: '#DCCBF4',
			sceneVacantCard: '#DCCBF4',
			sky: '#FFE0BC',
			haze: '#F5CCCD',
			cloud: '#FAE0D6',
			star: '#CD7C39',
			twinkle: '#B9789F',
			iconSub: '#EDB3A3',
			steam: '#A2837C',
			line: 'rgba(94, 40, 60, 0.16)',
			track: '#E0BDBB',
			progressTrack: '#E6D5CC',
			roomShade: 'rgba(240, 120, 70, 0.14)',
		},
		inks: {
			ink: '#3B2140',
			inkSub: '#6E5160',
			icon: '#754465',
			command: '#7A22CF',
			commandInk: '#FFFFFF',
			work: '#3A2F86',
			break: '#1B6833',
			task: '#2C2C7A',
			name: '#4F4036',
			breakInk: '#24532F',
			vacantInk: '#5A1FA8',
			sceneVacantInk: '#5A1FA8',
		},
	},
	twilightDark: {
		surfaces: {
			ground: '#E6DAEE',
			surface: '#F7F1FA',
			tint: '#DECFEE',
			card: '#FBF5F7',
			breakCard: '#DFE9DA',
			vacantCard: '#D0BCEC',
			sceneVacantCard: '#D0BCEC',
			sky: '#BDAFDD',
			haze: '#EBBFCD',
			cloud: '#E2CCE2',
			star: '#FFF3CF',
			twinkle: '#7E5FB0',
			iconSub: '#C6A8E4',
			steam: '#8D7A9B',
			line: 'rgba(70, 35, 110, 0.18)',
			track: '#B39CCB',
			progressTrack: '#D3C6DB',
			roomShade: 'rgba(120, 80, 150, 0.16)',
		},
		inks: {
			ink: '#2C1B45',
			inkSub: '#4E3D66',
			icon: '#563A7F',
			command: '#6A1BB8',
			commandInk: '#FFFFFF',
			work: '#2F2A7A',
			break: '#12582B',
			task: '#2C2C7A',
			name: '#4B3D4A',
			breakInk: '#204A2C',
			vacantInk: '#4C1A92',
			sceneVacantInk: '#4C1A92',
		},
	},
	twilightLight: {
		surfaces: {
			ground: '#3A2F5C',
			surface: '#4A3D70',
			tint: '#534279',
			card: '#453A67',
			breakCard: '#33554D',
			vacantCard: '#AD9ADA',
			sceneVacantCard: '#5B4E86',
			sky: '#40366F',
			haze: '#855A92',
			cloud: '#51407A',
			star: '#FFDDA0',
			twinkle: '#D3BFF2',
			iconSub: '#8A69A6',
			steam: '#C6B8DA',
			line: 'rgba(255, 255, 255, 0.16)',
			track: '#6C5A93',
			progressTrack: '#685A8C',
			roomShade: 'rgba(45, 25, 80, 0.2)',
		},
		inks: {
			ink: '#F7F0FD',
			inkSub: '#D6CAE8',
			icon: '#E4D3FA',
			command: '#D6BAFF',
			commandInk: '#2A2046',
			work: '#C6CCFF',
			break: '#A6E5BA',
			task: '#FAF6FF',
			name: '#DCD1EC',
			breakInk: '#D8F3DF',
			vacantInk: '#23163F',
			sceneVacantInk: '#F3ECFD',
		},
	},
	night: {
		surfaces: {
			ground: '#201A36',
			surface: '#2E2649',
			tint: '#3B3160',
			card: '#332B50',
			breakCard: '#27443D',
			vacantCard: '#A292D0',
			sceneVacantCard: '#4C4272',
			sky: '#2A2450',
			haze: '#3A3366',
			cloud: '#2C264C',
			star: '#FFD48F',
			twinkle: '#BCAAE6',
			iconSub: '#76559B',
			steam: '#B3A7CC',
			line: 'rgba(255, 255, 255, 0.14)',
			track: '#443B63',
			progressTrack: '#51476F',
			roomShade: 'rgba(16, 10, 46, 0.26)',
		},
		inks: {
			ink: '#F3EEFB',
			inkSub: '#B9AECF',
			icon: '#DAC6F6',
			command: '#C3A0FF',
			commandInk: '#201A36',
			work: '#AFBBFF',
			break: '#8FD8A8',
			task: '#F5F1FC',
			name: '#CFC5E2',
			breakInk: '#CDEDD6',
			vacantInk: '#1E1438',
			sceneVacantInk: '#D9CDF2',
		},
	},
	midnight: {
		surfaces: {
			ground: '#151522',
			surface: '#222234',
			tint: '#2F2F47',
			card: '#26273A',
			breakCard: '#233A33',
			vacantCard: '#8B7FB2',
			sceneVacantCard: '#3A3954',
			sky: '#171827',
			haze: '#26283E',
			cloud: '#1D1E2F',
			star: '#C9AF80',
			twinkle: '#7C7CA3',
			iconSub: '#544E6C',
			steam: '#85859B',
			line: 'rgba(255, 255, 255, 0.11)',
			track: '#3A3B52',
			progressTrack: '#42425B',
			roomShade: 'rgba(8, 8, 24, 0.42)',
		},
		inks: {
			ink: '#E4E4EE',
			inkSub: '#A7A7BD',
			icon: '#B5AFCF',
			command: '#AE9BDA',
			commandInk: '#151522',
			work: '#9DA8D8',
			break: '#86BE99',
			task: '#E6E6F0',
			name: '#B6B6C9',
			breakInk: '#BCDAC6',
			vacantInk: '#14101F',
			sceneVacantInk: '#BDB8D2',
		},
	},
}

/**
 * 文字の明暗が反転する間だけ使う、文字の載る面の色。
 * ほぼ黒とほぼ白のどちらの文字でも 4.5:1 以上になる明るさにそろえる。
 * 空席はどの時間帯も明るい面に濃い文字なので、ここには含めない。
 * 3Dで描いた部屋の空席は、ほかの面と一緒に明暗が反転するため含める。
 */
export const bridgeSurfaces = {
	ground: '#757386',
	surface: '#787385',
	tint: '#747486',
	card: '#787385',
	breakCard: '#637A6F',
	sceneVacantCard: '#787385',
	sky: '#747486',
	haze: '#7A7184',
} as const satisfies Partial<MonitorSurfaces>

/**
 * 文字の明暗が反転する前後に使う文字の色。面が中間の明るさの間と、
 * そこから新しい時間帯の色に落ち着くまでの間、どの面の上でも読める。
 */
export const bridgeInks: Readonly<Record<TextTone, MonitorInks>> = {
	dark: {
		ink: '#040006',
		inkSub: '#040006',
		icon: '#040006',
		command: '#040006',
		commandInk: '#FFFFFF',
		work: '#040006',
		break: '#040006',
		task: '#040006',
		name: '#040006',
		breakInk: '#040006',
		vacantInk: '#040006',
		sceneVacantInk: '#040006',
	},
	light: {
		ink: '#FFFFFF',
		inkSub: '#FFFFFF',
		icon: '#FFFFFF',
		command: '#FFFFFF',
		commandInk: '#040006',
		work: '#FFFFFF',
		break: '#FFFFFF',
		task: '#FFFFFF',
		name: '#FFFFFF',
		breakInk: '#FFFFFF',
		// 空席の面はどの時間帯も明るいため、白い文字にはしない。
		vacantInk: '#040006',
		sceneVacantInk: '#FFFFFF',
	},
}

export const getMonitorLook = (
	timeTheme: TimeTheme,
	textTone: TextTone,
): MonitorLook => {
	if (timeTheme === 'twilight') {
		return textTone === 'dark' ? 'twilightDark' : 'twilightLight'
	}
	return timeTheme
}
