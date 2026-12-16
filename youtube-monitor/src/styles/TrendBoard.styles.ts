import { css } from '@emotion/react'
import { trendMetrics } from '../lib/trend-fit'
import { monitorColor } from './MonitorPalette.styles'

/** 作業例の数は、この太さで描く幅を測って決める。 */
export const TREND_TEXT_WEIGHT = 700

/**
 * 部屋の表示が想定より広くなったときは、バーの外へはみ出さず、この幅のほうを縮める。
 * 入らなくなった作業例は「…」で省略される。
 */
export const trendBoard = css`
	flex: 0 1 ${trendMetrics.width}px;
	min-width: 0;
	display: flex;
	align-items: center;
	gap: ${trendMetrics.labelGap}px;
	font-weight: ${TREND_TEXT_WEIGHT};
`

/** 見出し。絵の下に文字を置き、ジャンル名と作業例に横幅を譲る。 */
export const label = css`
	flex: none;
	display: flex;
	flex-direction: column;
	align-items: flex-start;
	gap: ${trendMetrics.iconGap}px;
	color: ${monitorColor('inkSub')};
	font-size: ${trendMetrics.labelSize}px;
	line-height: 1;
`

/** ジャンル名と人数の行の下に、作業例の行を置く。 */
export const content = css`
	flex: 1 1 0;
	min-width: 0;
	display: flex;
	flex-direction: column;
	gap: ${trendMetrics.rowGap}px;
	line-height: 1.2;
`

export const headline = css`
	display: flex;
	align-items: baseline;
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
	min-width: 0;
	overflow: hidden;
	text-overflow: ellipsis;
	font-size: ${trendMetrics.examplesSize}px;
`
