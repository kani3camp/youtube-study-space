import type { Timestamp } from 'firebase/firestore'

export type SeatAppearance = {
	schema_version: number
	top_bar_color: string
	num_stars: number
}

/** バックエンド（system/core/repository の SeatState）と同じ値。 */
export type SeatState = 'work' | 'break'

export type Seat = {
	seat_id: number
	user_id: string
	user_display_name: string
	work_name: string
	/** null は、保存された入室時刻を読めなかったことを表す。 */
	entered_at: Timestamp | null
	/** null は、保存された退室予定の時刻を読めなかったことを表す。 */
	until: Timestamp | null
	/** null は、保存された外見を読めなかったことを表す。 */
	appearance: SeatAppearance | null
	menu_code: string
	state: SeatState
	current_state_started_at: Timestamp
	current_state_until: Timestamp
	cumulative_work_sec: number
	daily_cumulative_work_sec: number
	user_profile_image_url: string
}

export type Menu = {
	code: string
	name: string
	image: string
	/**
	 * 一覧（menu.json）に明記された番号。
	 * Firestore の `menu` から読んだ品にはなく、その場合は並び順（1始まり）を番号とする。
	 */
	number?: number
}

export type SetDesiredMaxSeatsResponse = {
	result: string
	message: string
}

export type WorkNameTrend = {
	ranking: {
		rank: number
		genre: string
		count: number
		examples: string[]
	}[]
	ranked_at: Timestamp
}
