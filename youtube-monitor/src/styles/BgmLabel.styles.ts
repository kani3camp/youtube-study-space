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

	& > div {
		overflow: hidden;
		text-overflow: ellipsis;
	}
`

export const title = css`
	font-size: 21px;
`

export const artist = css`
	color: ${monitorColor('inkSub')};
	font-size: 17px;
`
