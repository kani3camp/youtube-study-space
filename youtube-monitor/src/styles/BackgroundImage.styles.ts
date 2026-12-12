import { css } from '@emotion/react'
import { roomFrame } from './SeatsPage.styles'

/** ぼかした縁が枠の中に見えないよう、画像を枠より広げる幅（px） */
const BLEED_PX = 20

export const frame = css`
	${roomFrame}
	position: absolute;
	top: 0;
	left: 0;
	overflow: hidden;
`

export const backgroundImage = css`
	position: absolute;
	top: -${BLEED_PX}px;
	left: -${BLEED_PX}px;
	width: calc(100% + ${2 * BLEED_PX}px);
	height: calc(100% + ${2 * BLEED_PX}px);
	object-fit: cover;
	filter: blur(8px);
`
