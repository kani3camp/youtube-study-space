import { css } from '@emotion/react'
import { Constants } from '../lib/constants'
import { monitorColor } from './MonitorPalette.styles'

export const bottomBar = css`
	position: absolute;
	bottom: 0;
	left: 0;
	width: 100%;
	height: ${Constants.messageBarHeight}px;
	box-sizing: border-box;
	padding: 0 12px 0 30px;
	display: flex;
	align-items: center;
	justify-content: space-between;
	background-color: ${monitorColor('ground')};
	color: ${monitorColor('ink')};
	font-weight: 700;
	white-space: nowrap;
`
