import { css } from '@emotion/react'
import { monitorColor } from './MonitorPalette.styles'

export const timer = css`
	position: relative;
	width: 340px;
	height: 316px;
	margin: 0 auto;
`

export const backdrop = css`
	position: absolute;
	top: -84px;
	left: -30px;
`

/** 深夜は星を減らして静かな空にする。 */
export const livelyStars = css`
	[data-time-theme="midnight"] & {
		display: none;
	}
`

export const ring = css`
	position: absolute;
	top: -12px;
	left: 0;
	fill: none;
	stroke-width: 20;
	stroke-linecap: round;
`

export const labels = css`
	position: absolute;
	inset: 0;
	display: flex;
	flex-direction: column;
	align-items: center;
	justify-content: center;
	gap: 3px;
	white-space: nowrap;
`

export const state = css`
	height: 38px;
	display: flex;
	align-items: center;
	gap: 7px;
	font-size: 33px;
	font-weight: 800;
	line-height: 1.15;
`

export const remaining = css`
	font-size: 68px;
	font-weight: 800;
	line-height: 1;
	font-variant-numeric: tabular-nums;
`

export const next = css`
	height: 30px;
	color: ${monitorColor('inkSub')};
	font-size: 23px;
	line-height: 1.3;
`
