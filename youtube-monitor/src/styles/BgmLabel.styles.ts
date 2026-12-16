import { css } from '@emotion/react'
import { monitorColor } from './MonitorPalette.styles'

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

/** 曲名は2行まで折り返し、それでも入らない分だけ「…」で省略する。 */
export const title = css`
	display: -webkit-box;
	-webkit-box-orient: vertical;
	-webkit-line-clamp: 2;
	overflow: hidden;
	overflow-wrap: anywhere;
	white-space: normal;
	font-size: 21px;
	line-height: 1.2;
`

export const artist = css`
	overflow: hidden;
	text-overflow: ellipsis;
	color: ${monitorColor('inkSub')};
	font-size: 17px;
`
