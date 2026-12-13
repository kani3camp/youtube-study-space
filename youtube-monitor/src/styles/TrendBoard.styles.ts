import { css } from '@emotion/react'
import { trendMetrics } from '../lib/trend-fit'
import { monitorColor } from './MonitorPalette.styles'

/** 作業例の数は、この太さで描く幅を測って決める。 */
export const trendFontWeights = { text: 700, genre: 800 } as const

export const trendBoard = css`
	flex: none;
	width: ${trendMetrics.width}px;
	display: flex;
	align-items: center;
	gap: ${trendMetrics.labelGap}px;
	font-weight: ${trendFontWeights.text};
`

export const label = css`
	flex: none;
	display: flex;
	align-items: center;
	gap: ${trendMetrics.iconGap}px;
	color: ${monitorColor('inkSub')};
	font-size: ${trendMetrics.labelSize}px;
	line-height: 1;
`

export const content = css`
	min-width: 0;
	display: flex;
	align-items: baseline;
	line-height: 1.2;
`

export const genre = css`
	min-width: 0;
	overflow: hidden;
	text-overflow: ellipsis;
	margin-right: ${trendMetrics.countGap}px;
	font-size: ${trendMetrics.genreSize}px;
	font-weight: ${trendFontWeights.genre};
`

export const count = css`
	flex: none;
	color: ${monitorColor('inkSub')};
	font-size: ${trendMetrics.countSize}px;
`

export const examples = css`
	flex: none;
	margin-left: ${trendMetrics.examplesGap}px;
	font-size: ${trendMetrics.examplesSize}px;
`
