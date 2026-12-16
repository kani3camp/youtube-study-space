import { css } from '@emotion/react'
import { chipMetrics, trendMetrics } from '../lib/trend-fit'
import { monitorColor } from './MonitorPalette.styles'

/** チップの数は、この太さで描く幅を測って決める。 */
export const TREND_TEXT_WEIGHT = 700

/**
 * 部屋の表示が想定より広くなったときは、バーの外へはみ出さず、この幅のほうを縮める。
 * チップの数は実際の行の幅で決まるため、入らなくなったチップは丸ごと省かれる。
 */
export const trendBoard = css`
	flex: 0 1 ${trendMetrics.width}px;
	min-width: 0;
	display: flex;
	align-items: center;
	gap: ${trendMetrics.labelGap}px;
	font-weight: ${TREND_TEXT_WEIGHT};
`

/** 見出し。左に絵と見出しを横に並べ、右のジャンル名と作業例に横幅を譲る。 */
export const label = css`
	flex: none;
	display: flex;
	align-items: center;
	gap: ${trendMetrics.iconGap}px;
	color: ${monitorColor('inkSub')};
	font-size: ${trendMetrics.labelSize}px;
	line-height: 1;
`

/** ジャンル名と人数の行の下に、作業例のチップの行を置く。 */
export const content = css`
	flex: 1 1 0;
	min-width: 0;
	display: flex;
	flex-direction: column;
	gap: ${trendMetrics.rowGap}px;
`

export const headline = css`
	display: flex;
	align-items: baseline;
	line-height: 1.1;
`

/** ジャンル名だけが、入らないときに「…」で省略される。 */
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

export const chips = css`
	display: flex;
	gap: ${chipMetrics.gap}px;
`

export const chip = css`
	flex: none;
	display: flex;
	align-items: center;
	height: ${chipMetrics.height}px;
	padding: 0 ${chipMetrics.paddingX}px;
	border-radius: 999px;
	background-color: ${monitorColor('tint')};
	color: ${monitorColor('inkSub')};
	font-size: ${chipMetrics.textSize}px;
	line-height: 1;
`
