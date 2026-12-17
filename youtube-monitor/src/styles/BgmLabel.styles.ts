import { css } from '@emotion/react'
import { monitorColor } from './MonitorPalette.styles'

/**
 * 曲名が使える幅（px）。サイドバー（400）から左右の余白（26×2）、音符の絵（38）、
 * 絵との間隔（14）を除いたもの。
 */
export const TITLE_WIDTH_PX = 296
export const TITLE_MAX_SIZE_PX = 21
/** これより小さくは縮めず、入らない分は「…」で省略する。アーティスト名と同じ大きさ。 */
export const TITLE_MIN_SIZE_PX = 17
/** 曲名の幅は、この太さで測る。サイドバーの文字の太さと同じ。 */
export const TITLE_FONT_WEIGHT = 700

export const bgmLabel = css`
	height: 100%;
	display: flex;
	align-items: center;
	gap: 14px;
`

export const texts = css`
	flex: 1 1 0;
	min-width: 0;
	line-height: 1.25;
	white-space: nowrap;
`

export const title = css`
	overflow: hidden;
	text-overflow: ellipsis;
`

export const artist = css`
	overflow: hidden;
	text-overflow: ellipsis;
	color: ${monitorColor('inkSub')};
	font-size: 17px;
	font-weight: 500;
`
