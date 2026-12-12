import { css } from '@emotion/react'
import { Constants } from '../lib/constants'
import { monitorColor } from './MonitorPalette.styles'

export const roomLayout = css`
	position: relative;
	top: 0;
	left: 0;
	width: 100%;
	height: ${Constants.screenHeight - Constants.messageBarHeight}px;
	box-sizing: border-box;
	margin: auto;
	background-size: contain;
`

/** 時間帯に合わせて部屋画像だけに重ねる色。座席の色は変えない。 */
export const roomShade = css`
	position: absolute;
	inset: 0;
	background-color: ${monitorColor('roomShade')};
`

export const partition = css`
	position: absolute;
	background-color: #2d2b41;
`
