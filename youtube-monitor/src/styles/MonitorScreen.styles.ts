import { css } from '@emotion/react'
import { Constants } from '../lib/constants'
import { monitorColor } from './MonitorPalette.styles'

export const monitorScreen = css`
	position: relative;
	width: ${Constants.screenWidth}px;
	height: ${Constants.screenHeight}px;
	margin: 0;
	background-color: ${monitorColor('ground')};
`
