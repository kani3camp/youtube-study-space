import { css } from '@emotion/react'
import {
	bridgeInks,
	bridgeSurfaces,
	type MonitorInkName,
	type MonitorInks,
	type MonitorLook,
	type MonitorPalette,
	type MonitorSurfaceName,
	type MonitorSurfaces,
	monitorFadeSeconds,
	monitorPalettes,
	monitorSurfaceNames,
} from '../lib/monitor-palette'

type MonitorColorName = MonitorSurfaceName | MonitorInkName

const toKebabCase = (name: string): string =>
	name.replace(/[A-Z]/g, (char) => `-${char.toLowerCase()}`)

export const monitorColorProperty = (name: MonitorColorName): string =>
	`--monitor-${toKebabCase(name)}`

/** 配信画面の色を参照する CSS の値。色は monitorPaletteRoot を付けた要素の中で決まる。 */
export const monitorColor = (name: MonitorColorName): string =>
	`var(${monitorColorProperty(name)})`

const declarations = (
	colors: Partial<MonitorSurfaces> | Partial<MonitorInks>,
): string =>
	Object.entries(colors)
		.map(
			([name, value]) =>
				`${monitorColorProperty(name as MonitorColorName)}: ${value};`,
		)
		.join('\n')

const paletteDeclarations = ({ surfaces, inks }: MonitorPalette): string =>
	`${declarations(surfaces)}\n${declarations(inks)}`

/**
 * 面の色を <color> として登録する。登録した変数は、単色の背景だけでなく
 * グラデーションや SVG の塗りからも、同じ速さで変化して見える。
 */
export const monitorColorRegistrations: string = monitorSurfaceNames
	.map(
		(name) => `@property ${monitorColorProperty(name)} {
	syntax: '<color>';
	inherits: true;
	initial-value: ${monitorPalettes.day.surfaces[name]};
}`,
	)
	.join('\n')

const lookSelectors: Readonly<Record<MonitorLook, string>> = {
	dawn: "[data-time-theme='dawn']",
	day: "[data-time-theme='day']",
	sunset: "[data-time-theme='sunset']",
	twilightDark: "[data-time-theme='twilight'][data-text-tone='dark']",
	twilightLight: "[data-time-theme='twilight'][data-text-tone='light']",
	night: "[data-time-theme='night']",
	midnight: "[data-time-theme='midnight']",
}

const lookRules = Object.entries(lookSelectors)
	.map(
		([look, selector]) =>
			`&${selector} { ${paletteDeclarations(monitorPalettes[look as MonitorLook])} }`,
	)
	.join('\n')

/**
 * 時間帯の色を上書きする。twilight のセレクタは属性を2つ使うため、
 * こちらも文字の明暗を必ず併記して詳細度をそろえ、後に置く。
 */
const bridgeRules = (['dark', 'light'] as const)
	.map(
		(tone) => `
	&[data-contrast-bridge='true'][data-text-tone='${tone}'] {
		${declarations(bridgeSurfaces)}
		${declarations(bridgeInks[tone])}
		--monitor-transition-duration: 15s;
	}
	&[data-bridge-exit='true'][data-text-tone='${tone}'] {
		${declarations(bridgeInks[tone])}
	}`,
	)
	.join('\n')

export const monitorPaletteRoot = css`
	--monitor-transition-duration: ${monitorFadeSeconds}s;
	${paletteDeclarations(monitorPalettes.day)}
	transition: ${monitorSurfaceNames
		.map(
			(name) =>
				`${monitorColorProperty(name)} var(--monitor-transition-duration) linear`,
		)
		.join(', ')};

	${lookRules}
	${bridgeRules}
`
