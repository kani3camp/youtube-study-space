import { css } from '@emotion/react'
import { monitorColor } from './MonitorPalette.styles'

export const usage = css`
	display: flex;
	flex-direction: column;
	gap: 12px;
`

export const title = css`
	font-size: 27px;
`

export const leave = css`
	font-size: 20px;
`

/** チャットの入力欄に見立てた枠 */
export const chatBox = css`
	height: 68px;
	box-sizing: border-box;
	padding: 0 10px 0 18px;
	display: flex;
	align-items: center;
	justify-content: space-between;
	border: 3px solid ${monitorColor('command')};
	border-radius: 999px;
	background-color: ${monitorColor('surface')};
`

export const enter = css`
	display: flex;
	align-items: center;
	gap: 13px;
	font-size: 32px;
	font-weight: 800;
	line-height: 1;
	white-space: nowrap;
`

export const sendButton = css`
	width: 46px;
	height: 46px;
	display: flex;
	align-items: center;
	justify-content: center;
	border-radius: 999px;
	background-color: ${monitorColor('command')};
	color: ${monitorColor('commandInk')};
`
