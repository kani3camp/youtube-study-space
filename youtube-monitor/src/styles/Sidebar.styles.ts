import { css } from '@emotion/react'
import { Constants } from '../lib/constants'
import { monitorColor } from './MonitorPalette.styles'

/** 空のグラデーションが終わり、地の色に変わる位置（px）。雲の絵がこの境目を隠す。 */
const SKY_HEIGHT_PX = 440

/**
 * 背景の色は MonitorPalette の CSS 変数が時間をかけて変わることで移り変わる。
 * ここに transition を付けると二重に遅れるため付けない。
 */
export const sidebar = css`
	position: absolute;
	top: 0;
	right: 0;
	width: ${Constants.sideBarWidth}px;
	height: ${Constants.screenHeight}px;
	box-sizing: border-box;
	overflow: hidden;
	background: linear-gradient(
		180deg,
		${monitorColor('sky')} 0,
		${monitorColor('haze')} ${SKY_HEIGHT_PX}px,
		${monitorColor('ground')} ${SKY_HEIGHT_PX}px
	);
	color: ${monitorColor('ink')};
	font-weight: 700;
`

export const sections = css`
	position: absolute;
	top: 0;
	left: 0;
	width: 100%;
	height: ${Constants.screenHeight - Constants.messageBarHeight}px;
	box-sizing: border-box;
	padding: 20px 26px;
	display: flex;
	flex-direction: column;
	justify-content: space-between;
`

export const bgm = css`
	position: absolute;
	left: 26px;
	right: 26px;
	bottom: 0;
	height: ${Constants.messageBarHeight}px;
	box-sizing: border-box;
	border-top: 2px solid ${monitorColor('line')};
`

/** 各区画の見出しの行。左に見出し、右に補足を置く。 */
export const heading = css`
	display: flex;
	align-items: baseline;
	justify-content: space-between;
	gap: 8px;
	line-height: 1.2;
	white-space: nowrap;
`

export const title = css`
	font-weight: 800;
`

export const note = css`
	color: ${monitorColor('inkSub')};
`

export const command = css`
	color: ${monitorColor('command')};
	font-weight: 800;
`

// コマンドと引数の間には空白が要る（「!in作業名」は無効）。初めて見る人にも区切りが
// 分かるよう、ふつうの空白より広く空ける。
export const commandWithArgument = css`
	display: inline-flex;
	align-items: baseline;
	gap: 0.5em;
`
