import { css } from '@emotion/react'
import { seatNumberInk } from '../lib/cumulative-work-colors'
import { fontFamily } from '../lib/fonts'
import { rankBadgeBackground } from '../lib/rank-appearance'
import { monitorColor } from './MonitorPalette.styles'
import {
	seatRegularFontWeight,
	seatStrongFontWeight,
} from './seatBoxFontWeights'
import { generalSeatMetrics, memberSeatMetrics } from './seatBoxMetrics'

/** 基準の大きさでの px を、実際の座席の大きさに合わせる。 */
export const seatPx = (px: number): string =>
	`calc(${px}px * var(--seat-scale))`

/**
 * 座席の枠いっぱいに敷く不透明なカード。仕切り線に重ならないよう、
 * 枠の外に出る影や線は付けない。
 */
export const seat = css`
	--seat-ink: ${monitorColor('task')};
	--seat-ink-sub: ${monitorColor('name')};

	position: absolute;
	transform-origin: top left;
	overflow: hidden;
	background-color: ${monitorColor('card')};
	color: var(--seat-ink-sub);
	font-family: ${fontFamily};
	font-weight: ${seatRegularFontWeight};
	line-height: 1;
`

export const breakSeat = css`
	--seat-ink: ${monitorColor('breakInk')};
	--seat-ink-sub: ${monitorColor('breakInk')};

	background-color: ${monitorColor('breakCard')};
`

export const vacantSeat = css`
	display: flex;
	align-items: center;
	justify-content: center;
	background-color: ${monitorColor('vacantCard')};
	color: ${monitorColor('vacantInk')};
	white-space: nowrap;
`

export const generalVacantCommand = css`
	font-size: ${seatPx(42)};
`

export const memberVacantCommand = css`
	font-size: ${seatPx(58)};
`

/** 番号札と同じ色で上端に重ね、札の縁の線がここに出ないようにする。 */
const accentBar = css`
	position: absolute;
	top: 0;
	left: 0;
	right: 0;
`

export const generalAccentBar = css`
	${accentBar}
	height: ${seatPx(6)};
`

export const memberAccentBar = css`
	${accentBar}
	height: ${seatPx(8)};
`

const seatNumber = css`
	position: absolute;
	top: 0;
	left: 0;
	display: flex;
	align-items: center;
	justify-content: center;
	box-sizing: border-box;
	box-shadow: 0 0 0 1px rgba(44, 33, 80, 0.13);
	color: ${seatNumberInk};
	font-weight: ${seatStrongFontWeight};
`

/** 番号の上端は色帯の高さまで届くため、帯より手前に置く。 */
export const seatNumberText = css`
	position: relative;
	z-index: 1;
`

export const generalSeatNumber = css`
	${seatNumber}
	min-width: ${seatPx(34)};
	height: ${seatPx(22)};
	padding: ${seatPx(1)} ${seatPx(9)} 0 ${seatPx(11)};
	border-radius: 0 0 ${seatPx(13)} 0;
	font-size: ${seatPx(17)};
`

export const memberSeatNumber = css`
	${seatNumber}
	min-width: ${seatPx(44)};
	height: ${seatPx(30)};
	padding: ${seatPx(1)} ${seatPx(12)} 0 ${seatPx(14)};
	border-radius: 0 0 ${seatPx(16)} 0;
	font-size: ${seatPx(21)};
`

const badges = css`
	position: absolute;
	display: flex;
	align-items: center;
	color: var(--seat-ink);
	font-weight: ${seatStrongFontWeight};
	white-space: nowrap;
`

export const generalBadges = css`
	${badges}
	--rank-inline-padding: ${seatPx(5)};

	top: ${seatPx(6)};
	right: ${seatPx(8)};
	height: ${seatPx(19)};
	gap: ${seatPx(4)};
	font-size: ${seatPx(14)};
`

/** 3桁の番号札と、休憩中・R10 が並んでも重ならない間隔にする。 */
export const memberBadges = css`
	${badges}
	--rank-inline-padding: ${seatPx(7)};

	top: ${seatPx(8)};
	right: ${seatPx(12)};
	height: ${seatPx(24)};
	gap: ${seatPx(4)};
	font-size: ${seatPx(18)};
`

export const breakBadge = css`
	display: flex;
	align-items: center;
	gap: ${seatPx(3)};

	& > svg {
		width: 1em;
		height: 1em;
	}
`

export const starsBadge = css`
	color: var(--seat-ink-sub);
`

export const rankBadge = css`
	display: flex;
	align-items: center;
	gap: ${seatPx(2)};
	padding: ${seatPx(1)} var(--rank-inline-padding);
	border-radius: 999px;
	background-color: ${rankBadgeBackground};
`

export const rankBadgeCrown = css`
	width: 1em;
	height: 1em;
	flex: none;
`

export const generalBody = css`
	position: absolute;
	top: ${seatPx(22)};
	left: ${seatPx(generalSeatMetrics.bodyInlinePadding)};
	right: ${seatPx(generalSeatMetrics.bodyInlinePadding)};
	bottom: ${seatPx(1)};
	display: flex;
	flex-direction: column;
	align-items: center;
	justify-content: center;
	gap: ${seatPx(2)};
	text-align: center;
`

export const memberBody = css`
	position: absolute;
	top: ${seatPx(30)};
	left: ${seatPx(memberSeatMetrics.bodyLeft)};
	right: ${seatPx(memberSeatMetrics.bodyRight)};
	bottom: ${seatPx(33)};
	display: flex;
	align-items: center;
	gap: ${seatPx(memberSeatMetrics.avatarGap)};
`

export const memberText = css`
	min-width: 0;
	display: flex;
	flex-direction: column;
	gap: ${seatPx(2)};
`

/**
 * g・y・p などの下の端は、行の高さより少し下まで届く。文字の位置を変えずに、
 * 切り取る範囲だけをそこまで広げる。
 */
export const descenderSpace = css`
	padding-bottom: 0.1em;
	margin-bottom: -0.1em;
`

/**
 * 改行してよい位置には幅のない文字が入っている。それ以外では、
 * 1行より長い語を除いて改行しない。
 */
export const workName = css`
	max-width: 100%;
	display: -webkit-box;
	-webkit-box-orient: vertical;
	-webkit-line-clamp: 2;
	overflow: hidden;
	color: var(--seat-ink);
	font-weight: ${seatStrongFontWeight};
	line-height: 1.13;
	word-break: keep-all;
	overflow-wrap: anywhere;
	text-wrap: balance;
`

export const nameRow = css`
	max-width: 100%;
	display: flex;
	align-items: center;
	gap: ${seatPx(4)};
	line-height: 1.2;
`

export const displayName = css`
	min-width: 0;
	overflow: hidden;
	text-overflow: ellipsis;
	white-space: nowrap;
	${descenderSpace}
`

/** メニュー画像は絵の周りに余白があるため、行の高さを変えずに少しはみ出させる。 */
export const generalMenuImage = css`
	flex: none;
	width: ${seatPx(25)};
	height: ${seatPx(25)};
	margin: ${seatPx(-4)} ${seatPx(-2)};
	object-fit: contain;
`

export const memberMenuImage = css`
	flex: none;
	width: ${seatPx(27)};
	height: ${seatPx(27)};
	margin: ${seatPx(-4)} ${seatPx(-2)};
	object-fit: contain;
`

export const profileImage = css`
	flex: none;
	width: ${seatPx(memberSeatMetrics.avatarSize)};
	height: ${seatPx(memberSeatMetrics.avatarSize)};
	border-radius: 999px;
	object-fit: cover;
`

export const memberTime = css`
	position: absolute;
	left: ${seatPx(12)};
	right: ${seatPx(12)};
	bottom: ${seatPx(7)};
	font-size: ${seatPx(17)};
	white-space: nowrap;
`

export const memberTimeTrack = css`
	height: ${seatPx(5)};
	margin-bottom: ${seatPx(6)};
	border-radius: ${seatPx(3)};
	overflow: hidden;
	background-color: ${monitorColor('progressTrack')};
`

export const memberTimeProgress = css`
	height: 100%;
	background-color: var(--seat-ink);
`

export const memberTimeLabels = css`
	display: flex;
	justify-content: space-between;
`
