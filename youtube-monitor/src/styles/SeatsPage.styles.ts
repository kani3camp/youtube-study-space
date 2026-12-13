import { css } from '@emotion/react'
import { Constants } from '../lib/constants'
import { monitorColor } from './MonitorPalette.styles'

/** 部屋を表示する枠。右下の角は、サイドバーと下部バーが続いて見えるように丸める。 */
export const roomFrame = css`
	width: ${Constants.screenWidth - Constants.sideBarWidth}px;
	height: ${Constants.screenHeight - Constants.messageBarHeight}px;
	border-radius: 0 0 30px 0;
`

/** 角の丸みは部屋画像だけに付け、角にある座席は欠けさせない。 */
export const roomImage = css`
	border-radius: 0 0 30px 0;
`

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
	border-radius: 0 0 30px 0;
	background-color: ${monitorColor('roomShade')};
`

export const partition = css`
	position: absolute;
	background-color: #2d2b41;
`
