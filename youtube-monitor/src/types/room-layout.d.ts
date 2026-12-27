/** 席の灯りの絵1枚。部屋の絵に screen で重ねる差分で、光の届く範囲だけを切り出してある。 */
export type SeatLight = {
	/** RoomLayout の seats の id */
	seat_id: number
	/** warm はつき始めの濃い橙、light は残りの光。つく順番と速さが違う。 */
	kind: 'warm' | 'light'
	image: string
	x: number
	y: number
	width: number
	height: number
}

/** 日本時間の「HH:MM」 */
export type ClockTime = `${number}:${number}`

/**
 * 3Dで描いた部屋の絵。時刻の前後2枚の絵を混ぜて、部屋の明るさを一日かけて変え、
 * 夜は席の灯りを重ねる。一般席として出すときは全席、メンバー席として出すときは人のいる席
 * だけをともす。位置と大きさは room_shape の座標。
 */
export type RoomScene = {
	/** 時刻の早い順。どの絵も席の灯りは消えている。最後の絵は、0時をまたいで最初の絵へつながる。 */
	frames: { at: ClockTime; image: string }[]
	/** 席の灯りが [ともり始める, 全部の明るさになる] 時刻と、[弱め始める, 消える] 時刻 */
	lamps: { on: [ClockTime, ClockTime]; off: [ClockTime, ClockTime] }
	seat_lights: SeatLight[]
	/** この絵での席の位置。席数の計算には RoomLayout の seats だけを使うため、数と番号はそろえる。 */
	seats: RoomLayout['seats']
}

export type RoomLayout = {
	/** 指定した部屋は、floor_image の代わりにこの絵を使い、席もこの絵の位置に置く。 */
	scene?: RoomScene
	/**
	 * true の部屋は、scene の絵に、夜だけ部屋全体の弱い明かり（ROOM_NIGHT_LIGHT）を足す。
	 * 絵ごとに見え方を確かめた部屋だけで使う。scene のない部屋では使われない。
	 */
	night_light?: boolean
	floor_image: string
	font_size_ratio: number
	room_shape: {
		height: number
		width: number
	}
	seat_shape: {
		height: number
		width: number
	}
	partition_shapes: {
		name: string
		width: number
		height: number
	}[]
	seats: {
		id: number
		x: number
		y: number
		rotate: number // CSSのtransform仕様に合わせた回転方向と単位。
	}[]
	partitions: {
		id: number
		x: number
		y: number
		shape_type: string
		rotate: number
	}[]
}
