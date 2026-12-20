import { css } from '@emotion/react'
import { monitorColor } from './MonitorPalette.styles'

export const usage = css`
	position: relative;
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

/**
 * 退室のコマンドを、下の入力枠と同じ「枠線つきの丸い形」にして目に留まりやすくする。
 * 見出しの行の高さ（タイトルの行の高さ）を変えないよう、枠の縦の大きさは負の余白で
 * 行の計算から除く。ほかの区画の位置はこの高さで決まる。
 */
export const leaveCommand = css`
	display: inline-block;
	box-sizing: border-box;
	padding: 0 9px;
	border: 2px solid ${monitorColor('command')};
	border-radius: 999px;
	background-color: ${monitorColor('surface')};
	font-size: 22px;
	line-height: 1.2;
	margin: -4px 0;
`

/** チャットの入力欄に見立てた枠 */
export const chatBox = css`
	height: 68px;
	box-sizing: border-box;
	padding: 0 10px 0 14px;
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
	gap: 10px;
	font-size: 32px;
	font-weight: 800;
	line-height: 1;
	white-space: nowrap;
`

/** 入力枠と下の区画の位置を保つため、区画間の余白に注記を置く。 */
export const workHint = css`
	position: absolute;
	top: calc(100% + 6px);
	inset-inline: 0;
	margin: 0;
	text-align: center;
	font-size: 18px;
	line-height: 1.2;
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
