import { type FirebaseApp, getApp, getApps, initializeApp } from 'firebase/app'
import type {
	DocumentData,
	FirestoreDataConverter,
	QueryDocumentSnapshot,
	SnapshotOptions,
} from 'firebase/firestore'
import type { Menu, Seat, SeatAppearance, WorkNameTrend } from '../types/api'
import { getFirebaseConfig } from './firebase-config'
import { seatAppearanceV2SchemaVersion } from './seat-appearance-schema'
import { parseWorkNameTrendFromFirestore } from './work-name-trend'

export { getFirebaseConfig } from './firebase-config'

export const getFirebaseApp = (): FirebaseApp => {
	return getApps().length === 0 ? initializeApp(getFirebaseConfig()) : getApp()
}

export type SystemConstants = {
	max_seats: number
	member_max_seats: number
	min_vacancy_rate: number
	youtube_membership_enabled: boolean
	fixed_max_seats_enabled: boolean
}

const isBoolean = (value: unknown): boolean => typeof value === 'boolean'

/** 席数制御に使う項目はすべて必須。項目を増やすときは検証も必ず定義する。 */
const systemConstantsValidators: Record<
	keyof SystemConstants,
	(value: unknown) => boolean
> = {
	max_seats: Number.isInteger,
	member_max_seats: Number.isInteger,
	min_vacancy_rate: Number.isFinite,
	youtube_membership_enabled: isBoolean,
	fixed_max_seats_enabled: isBoolean,
}

const systemConstantsFields = Object.keys(
	systemConstantsValidators,
) as (keyof SystemConstants)[]

/** 欠けている項目と型が合わない項目の名前を返す。空なら席数制御に使える。 */
export const findInvalidSystemConstantsFields = (
	constants: SystemConstants,
): (keyof SystemConstants)[] =>
	systemConstantsFields.filter(
		(field) => !systemConstantsValidators[field](constants[field]),
	)

/** 席数制御に使う項目の値がすべて同じか。 */
export const isSameSystemConstants = (
	a: SystemConstants,
	b: SystemConstants,
): boolean => systemConstantsFields.every((field) => a[field] === b[field])

export const firestoreConstantsConverter: FirestoreDataConverter<SystemConstants> =
	{
		toFirestore(constants: SystemConstants): DocumentData {
			return {
				'max-seats': constants.max_seats,
				'member-max-seats': constants.member_max_seats,
				'min-vacancy-rate': constants.min_vacancy_rate,
				'youtube-membership-enabled': constants.youtube_membership_enabled,
				'fixed-max-seats-enabled': constants.fixed_max_seats_enabled,
			}
		},
		fromFirestore(
			snapshot: QueryDocumentSnapshot,
			options: SnapshotOptions,
		): SystemConstants {
			const data = snapshot.data(options)
			return {
				max_seats: data['max-seats'],
				member_max_seats: data['member-max-seats'],
				min_vacancy_rate: data['min-vacancy-rate'],
				youtube_membership_enabled: data['youtube-membership-enabled'],
				fixed_max_seats_enabled: data['fixed-max-seats-enabled'],
			}
		},
	}

function readSeatAppearanceV2(
	appearance: DocumentData | undefined,
	seatId: unknown,
): SeatAppearance {
	const schemaVersion = appearance?.['schema-version']
	if (
		appearance === undefined ||
		schemaVersion !== seatAppearanceV2SchemaVersion
	) {
		throw new Error(
			`Unsupported SeatAppearance schema-version ${String(schemaVersion)} for seat ${String(seatId)}; expected schema-version ${seatAppearanceV2SchemaVersion.toString()}`,
		)
	}

	const topBarColor = appearance['top-bar-color']
	const rank = appearance.rank
	const rankVisible = appearance['rank-visible']
	const numStars = appearance['num-stars']
	if (
		typeof topBarColor !== 'string' ||
		topBarColor.length === 0 ||
		!Number.isInteger(rank) ||
		rank < 1 ||
		rank > 10 ||
		typeof rankVisible !== 'boolean' ||
		!Number.isInteger(numStars) ||
		numStars < 0
	) {
		throw new Error(`Malformed SeatAppearance V2 for seat ${String(seatId)}`)
	}

	return {
		schema_version: seatAppearanceV2SchemaVersion,
		top_bar_color: topBarColor,
		rank,
		rank_visible: rankVisible,
		num_stars: numStars,
	}
}

/** 表示する文字は幅を測るため、欠けた値や文字列以外の値も文字列にそろえる。 */
const readText = (value: unknown): string =>
	value === undefined || value === null ? '' : String(value)

export const firestoreSeatConverter: FirestoreDataConverter<Seat> = {
	toFirestore(seat: Seat): DocumentData {
		const appearance = seat.appearance
		return {
			'seat-id': seat.seat_id,
			'user-id': seat.user_id,
			'user-display-name': seat.user_display_name,
			'work-name': seat.work_name,
			'entered-at': seat.entered_at,
			until: seat.until,
			appearance: {
				'schema-version': seatAppearanceV2SchemaVersion,
				'top-bar-color': appearance.top_bar_color,
				rank: appearance.rank,
				'rank-visible': appearance.rank_visible,
				'num-stars': appearance.num_stars,
			},
			'menu-code': seat.menu_code,
			state: seat.state,
			'current-state-started-at': seat.current_state_started_at,
			'current-state-until': seat.current_state_until,
			'cumulative-work-sec': seat.cumulative_work_sec,
			'daily-cumulative-work-sec': seat.daily_cumulative_work_sec,
		}
	},
	fromFirestore(
		snapshot: QueryDocumentSnapshot,
		options: SnapshotOptions,
	): Seat {
		const data = snapshot.data(options)
		return {
			seat_id: data['seat-id'],
			user_id: data['user-id'],
			user_display_name: readText(data['user-display-name']),
			work_name: readText(data['work-name']),
			entered_at: data['entered-at'],
			until: data.until,
			appearance: readSeatAppearanceV2(data.appearance, data['seat-id']),
			menu_code: data['menu-code'],
			state: data.state,
			current_state_started_at: data['current-state-started-at'],
			current_state_until: data['current-state-until'],
			cumulative_work_sec: data['cumulative-work-sec'],
			daily_cumulative_work_sec: data['daily-cumulative-work-sec'],
			user_profile_image_url: data['user-profile-image-url'],
		}
	},
}

export const firestoreMenuConverter: FirestoreDataConverter<Menu> = {
	toFirestore(menu: Menu): DocumentData {
		return {
			code: menu.code,
			name: menu.name,
			image: menu.image,
		}
	},
	fromFirestore(
		snapshot: QueryDocumentSnapshot,
		options: SnapshotOptions,
	): Menu {
		const data = snapshot.data(options)
		return {
			code: data.code,
			name: readText(data.name),
			image: data.image ?? '',
		}
	},
}

export const firestoreWorkNameTrendConverter: FirestoreDataConverter<WorkNameTrend> =
	{
		toFirestore(workNameTrend: WorkNameTrend): DocumentData {
			return {
				ranking: workNameTrend.ranking,
				'ranked-at': workNameTrend.ranked_at,
			}
		},
		fromFirestore(
			snapshot: QueryDocumentSnapshot,
			options: SnapshotOptions,
		): WorkNameTrend {
			return parseWorkNameTrendFromFirestore(snapshot.data(options))
		},
	}
