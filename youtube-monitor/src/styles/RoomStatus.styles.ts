import { css } from '@emotion/react'
import { monitorColor } from './MonitorPalette.styles'

export const roomStatus = css`
	flex: none;
	display: flex;
	align-items: center;
	gap: 36px;
`

export const people = css`
	display: flex;
	align-items: center;
	gap: 12px;
`

export const peopleText = css`
	display: flex;
	align-items: baseline;
	gap: 5px;
	font-size: 27px;
	font-weight: 800;
	line-height: 1;
`

export const peopleNumber = css`
	font-size: 46px;
	font-variant-numeric: tabular-nums;
`

export const room = css`
	display: flex;
	align-items: center;
	gap: 12px;
`

export const dots = css`
	display: flex;
	align-items: center;
`

export const dot = css`
	flex: none;
	border-radius: 999px;
`

export const roomName = css`
	display: flex;
	flex-direction: column;
	gap: 5px;
	color: ${monitorColor('inkSub')};
	font-size: 21px;
	line-height: 1;
`

export const memberOnly = css`
	font-size: 17px;
`
