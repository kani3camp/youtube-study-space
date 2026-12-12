import { css } from '@emotion/react'
import { trendMetrics } from '../lib/trend-fit'
import { monitorColor } from './MonitorPalette.styles'

/** 収まる作業例の数を数えるときの太さ。一番太い文字で測り、足りなくならないようにする。 */
export const trendMeasureFontWeight = 800

export const trendBoard = css`
	flex: none;
	width: ${trendMetrics.width}px;
	display: flex;
	align-items: center;
	gap: ${trendMetrics.labelGap}px;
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
	font-weight: 800;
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
