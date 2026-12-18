import { css } from '@emotion/react'
import { ROOM_NIGHT_LIGHT } from '../lib/room-night-light'
import { seatLightFade } from '../lib/seat-light-fade'
import { steppedEasing } from '../lib/stepped-easing'
import { monitorColor, monitorColorProperty } from './MonitorPalette.styles'

const cornerRadius = '0 0 30px 0'

/** 部屋の絵を1枚も出せない間に見せる地の色 */
export const plainRoom = css`
	border-radius: ${cornerRadius};
	background-color: ${monitorColor('tint')};
`

/** 部屋の絵を出している間だけ、席の灯りより目立たないように空席の色を置き換える。 */
export const sceneRoom = css`
	${monitorColorProperty('vacantCard')}: ${monitorColor('sceneVacantCard')};
	${monitorColorProperty('vacantInk')}: ${monitorColor('sceneVacantInk')};
`

/** 灯りの合成をこの中に閉じ込め、座席に光を足さない。 */
export const scene = css`
	position: absolute;
	inset: 0;
	overflow: hidden;
	border-radius: ${cornerRadius};
	isolation: isolate;
`

export const sceneBackground = css`
	position: absolute;
	inset: 0;
	width: 100%;
	height: 100%;
	max-width: none;
`

/**
 * 夜に部屋全体へ足す弱い明かり（ROOM_NIGHT_LIGHT）。部屋の絵と直接重ねるため、lamps の外に置く。
 * opacity を付けた lamps の中に入れると、別の重ね合わせの中で絵と混ざらず、色の膜になる。
 */
export const roomNightLight = css`
	position: absolute;
	inset: 0;
	mix-blend-mode: color-dodge;
	background-color: ${ROOM_NIGHT_LIGHT.color};
	pointer-events: none;
`

export const lamps = css`
	position: absolute;
	inset: 0;
`

/**
 * 朝夕に、全席の灯りをまとめて薄くする。席ごとの opacity には触れないため、灯りが
 * つく・消える途中で濃さが変わっても跳ばない。opacity を付けた要素の中は別の重ね合わせに
 * なるので、外側にも screen を付ける。全部の明るさのときは、重ねる手間を省くため付けない。
 */
export const dimmedLamps = css`
	mix-blend-mode: screen;
`

/** 灯り1つの変化を1秒間に進める段数。GPU が使えない OBS での負荷を抑えるため、画面の更新より少なくする。 */
const LIGHT_STEPS_PER_SECOND = 15

const lightTransition = (
	[delaySeconds, seconds]: readonly [delaySeconds: number, seconds: number],
	curve: Parameters<typeof steppedEasing>[0],
): string =>
	`opacity ${seconds}s ${steppedEasing(curve, Math.round(seconds * LIGHT_STEPS_PER_SECOND))} ${delaySeconds}s`

/**
 * 1席ぶんの灯り。約3秒でつき、light は5秒、warm は6秒で消える。つくときは warm を
 * 先に、消えるときは warm を最後に動かす。light だけが先に見えると、かさが灰色に見える。
 *
 * will-change は付けない。付けると消えている席の分まで合成用の面を持ち続ける。
 * 付けなければ、変化が終わるたびに1枚の絵へまとまる。
 *
 * 部屋の絵を出す前と、灯りの画像を読み込む前は transition を付けない（data-animated）。
 * 部屋を出した時点で着席している席の灯りが、つく途中から見えることを防ぐ。
 * ページが表示に変わるときも、display: none から戻るため transition は始まらない。
 */
export const seatLight = css`
	position: absolute;
	max-width: none;
	mix-blend-mode: screen;
	opacity: 0;
	transition: ${lightTransition(seatLightFade.light.off, [0.3, 0, 0.5, 1])};

	&[data-kind="warm"] {
		transition: ${lightTransition(seatLightFade.warm.off, [0.4, 0, 0.6, 1])};
	}

	&[data-lit="true"] {
		opacity: 1;
		transition: ${lightTransition(seatLightFade.light.on, [0.35, 0, 0.4, 1])};
	}

	&[data-kind="warm"][data-lit="true"] {
		transition: ${lightTransition(seatLightFade.warm.on, [0.3, 0, 0.4, 1])};
	}

	&[data-kind][data-lit][data-animated="false"] {
		transition: none;
	}

	@media (prefers-reduced-motion: reduce) {
		&[data-kind][data-lit][data-animated] {
			transition: none;
		}
	}
`
