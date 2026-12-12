import { css } from '@emotion/react'
import { monitorColor } from './MonitorPalette.styles'

export const clock = css`
	display: flex;
	align-items: baseline;
	justify-content: space-between;
	white-space: nowrap;
`

export const date = css`
	color: ${monitorColor('inkSub')};
	font-size: 24px;
	line-height: 1.2;
`

export const time = css`
	font-size: 46px;
	font-weight: 800;
	line-height: 1;
	font-variant-numeric: tabular-nums;
`
