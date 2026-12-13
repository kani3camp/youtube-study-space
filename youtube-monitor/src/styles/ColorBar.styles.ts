import { css } from '@emotion/react'
import { monitorColor } from './MonitorPalette.styles'

export const colorBar = css`
	display: flex;
	flex-direction: column;
	gap: 8px;
`

export const title = css`
	font-size: 21px;
`

export const unit = css`
	font-size: 16px;
`

export const strip = css`
	height: 22px;
	box-sizing: border-box;
	display: flex;
	overflow: hidden;
	border: 1px solid ${monitorColor('line')};
	border-radius: 999px;
`

export const segment = css`
	flex: 1 1 0;
`

export const labels = css`
	position: relative;
	height: 22px;
	color: ${monitorColor('inkSub')};
	font-size: 17px;
	line-height: 22px;
`

export const label = css`
	position: absolute;
	transform: translateX(-50%);

	&:first-of-type {
		transform: none;
	}
`
