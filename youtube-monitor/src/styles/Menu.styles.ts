import { css } from '@emotion/react'
import { monitorColor } from './MonitorPalette.styles'

const CARD_HEIGHT_PX = 177

/** カードの内側の幅。名前の大きさの計算と、はみ出しの省略の両方に使う。 */
export const menuNameWidthPx = 152
export const menuNameMaxSizePx = 24
export const menuNameMinSizePx = 16
export const menuNameFontWeight = 700

export const menu = css`
	display: flex;
	flex-direction: column;
	gap: 10px;
`

export const title = css`
	font-size: 24px;
`

export const notice = css`
	font-size: 16px;
`

/** 品が届く前も同じ高さを保ち、ほかの区画の位置を動かさない。 */
export const pages = css`
	height: ${CARD_HEIGHT_PX}px;
`

export const page = css`
	height: 100%;
	gap: 12px;
`

const slot = css`
	flex: 1 1 0;
	min-width: 0;
	box-sizing: border-box;
`

export const card = css`
	${slot}
	padding: 10px 8px 14px;
	display: flex;
	flex-direction: column;
	align-items: center;
	gap: 7px;
	border-radius: 20px;
	background-color: ${monitorColor('surface')};
`

export const emptyCard = css`
	${slot}
`

export const image = css`
	flex: none;
	object-fit: contain;
`

export const name = css`
	max-width: 100%;
	height: 28px;
	overflow: hidden;
	text-overflow: ellipsis;
	white-space: nowrap;
	font-weight: ${menuNameFontWeight};
	line-height: 28px;
`

export const command = css`
	padding: 4px 12px;
	border-radius: 9px;
	background-color: ${monitorColor('tint')};
	color: ${monitorColor('command')};
	font-size: 22px;
	font-weight: 800;
	line-height: 1.2;
	white-space: nowrap;
`
