import type { SeatLight } from '../types/room-layout'

/**
 * 夜、誰もいない席にも残す灯りの濃さ（0〜1）。着席中の席は 1 でともる。
 *
 * 席の灯りの絵を、部屋の明かりが届いた弱い光として薄く重ね、空いている席を真っ暗に
 * 沈ませない。かさの光（warm）は、ランプがついて人がいるように見えるため残さない。
 * 朝夕は、着席中の席の灯りと一緒に、全席をまとめた要素の濃さで薄くなる。日中は出さない。
 */
export const VACANT_SEAT_LIGHT_LEVEL = {
	light: 0.25,
	warm: 0,
} as const satisfies Record<SeatLight['kind'], number>
