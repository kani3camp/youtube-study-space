/**
 * 夜に、3Dで描いた部屋の全体へ足す弱い暖かい明かり。
 *
 * 夜の絵は灯りを消した部屋なので、灯りをともさない席のあたりが暗く沈む。部屋の照明を気持ちだけ
 * つけたように、全体を少し明るくする。color-dodge で重ねるため、明るさは絵の明るさに
 * 比例して上がり、暗い所が白っぽく浮かない。夜らしさと、ともした席の灯りとの差は残す。
 *
 * 濃さは席の灯りと同じ時間帯の変化（lampLevel）に合わせ、夕方につき始め、明け方に消える。
 * 日中は出さない。明るさの調整は level（0〜1）で行い、color はそのときの最大の明るさと色味。
 */
export const ROOM_NIGHT_LIGHT = {
	color: '#402810',
	level: 0.8,
} as const

const channelsOf = (color: string): number[] =>
	[1, 3, 5].map(
		(start) => Number.parseInt(color.slice(start, start + 2), 16) / 255,
	)

/** 色ごとに、元の明るさの何倍になるか。color-dodge は b / (1 - c) を level の濃さで重ねる。 */
export const getRoomNightLightGains = ({
	color,
	level,
}: {
	color: string
	level: number
} = ROOM_NIGHT_LIGHT): number[] =>
	channelsOf(color).map((channel) => 1 + (level * channel) / (1 - channel))
