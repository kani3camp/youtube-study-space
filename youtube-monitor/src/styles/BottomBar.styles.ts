import { css } from '@emotion/react'
import { Constants } from '../lib/constants'
import { monitorColor } from './MonitorPalette.styles'

/** 人数・部屋の表示と作業トレンドの間に必ず空ける間隔（px） */
export const ROOM_STATUS_TREND_GAP_PX = 24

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
	gap: ${ROOM_STATUS_TREND_GAP_PX}px;
	background-color: ${monitorColor('ground')};
	color: ${monitorColor('ink')};
	font-weight: 700;
	white-space: nowrap;
`
