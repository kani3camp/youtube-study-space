import type { Timestamp } from 'firebase/firestore'

export type SeatAppearance = {
	schema_version: number
	top_bar_color: string
	rank: number
	rank_visible: boolean
	num_stars: number
}

/** バックエンド（system/core/repository の SeatState）と同じ値。 */
export type SeatState = 'work' | 'break'

export type Seat = {
	seat_id: number
	user_id: string
	user_display_name: string
	work_name: string
	entered_at: Timestamp
	until: Timestamp
	appearance: SeatAppearance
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
