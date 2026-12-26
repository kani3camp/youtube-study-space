import { type FirebaseApp, getApp, getApps, initializeApp } from 'firebase/app'
import {
	type DocumentData,
	type FirestoreDataConverter,
	type QueryDocumentSnapshot,
	type SnapshotOptions,
	Timestamp,
} from 'firebase/firestore'
import type { Menu, Seat, SeatAppearance, WorkNameTrend } from '../types/api'
import { getFirebaseConfig } from './firebase-config'
import {
	InvalidSeatAppearanceError,
	type SeatAppearanceIssue,
	seatAppearanceV2SchemaVersion,
} from './seat-appearance-schema'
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

/** 席を表示する場所が決まるか。 */
const isPlaceableSeat = (seat: Seat): boolean =>
	Number.isSafeInteger(seat.seat_id) && seat.seat_id > 0

/** 保存された値がマップなどでも、文字列への変換で例外を出さずに、エラーの文へ入れる。 */
const describeNumber = (value: unknown): string =>
	typeof value === 'number' ? value.toString() : typeof value

/** 外見が V2 の形でなければ、ほかの版として解釈せずに例外を投げる。 */
function readSeatAppearanceV2(
	appearance: DocumentData | undefined,
	seatWithoutAppearance: Seat,
): SeatAppearance {
	const seatId = describeNumber(seatWithoutAppearance.seat_id)
	const createError = (message: string, issue: SeatAppearanceIssue): Error =>
		isPlaceableSeat(seatWithoutAppearance)
			? new InvalidSeatAppearanceError(message, issue, seatWithoutAppearance)
			: new Error(message)
	const schemaVersion = appearance?.['schema-version']
	if (
		appearance === undefined ||
		schemaVersion !== seatAppearanceV2SchemaVersion
	) {
		throw createError(
			`Unsupported SeatAppearance schema-version ${describeNumber(schemaVersion)} for seat ${seatId}; expected schema-version ${seatAppearanceV2SchemaVersion.toString()}`,
			'unsupported_version',
		)
	}

	// ランク機能は終了した。席のデータに残る rank・rank-visible は表示に使わず、
	// 有無や型にかかわらず読み飛ばす（これらの値を理由に席の一覧の購読を失敗させない）。
	const topBarColor = appearance['top-bar-color']
	const numStars = appearance['num-stars']
	if (
		typeof topBarColor !== 'string' ||
		topBarColor.length === 0 ||
		!Number.isInteger(numStars) ||
		numStars < 0
	) {
		throw createError(
			`Malformed SeatAppearance V2 for seat ${seatId}`,
			'malformed_fields',
		)
	}

	return {
		schema_version: seatAppearanceV2SchemaVersion,
		top_bar_color: topBarColor,
		num_stars: numStars,
	}
}

/** 表示する文字は幅を測るため、欠けた値や文字列以外の値も文字列にそろえる。 */
const readText = (value: unknown): string =>
	value === undefined || value === null ? '' : String(value)

/** 1席の時刻が読めなくても部屋全体が描けなくならないよう、時刻でない値は null にそろえる。 */
const readTimestamp = (value: unknown): Timestamp | null =>
	value instanceof Timestamp ? value : null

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
			appearance: appearance && {
				'schema-version': seatAppearanceV2SchemaVersion,
				'top-bar-color': appearance.top_bar_color,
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
		const seatWithoutAppearance: Seat = {
			seat_id: data['seat-id'],
			user_id: data['user-id'],
			user_display_name: readText(data['user-display-name']),
			work_name: readText(data['work-name']),
			entered_at: readTimestamp(data['entered-at']),
			until: readTimestamp(data.until),
			appearance: null,
			menu_code: data['menu-code'],
			state: data.state,
			current_state_started_at: data['current-state-started-at'],
			current_state_until: data['current-state-until'],
			cumulative_work_sec: data['cumulative-work-sec'],
			daily_cumulative_work_sec: data['daily-cumulative-work-sec'],
			user_profile_image_url: data['user-profile-image-url'],
		}
		return {
			...seatWithoutAppearance,
			appearance: readSeatAppearanceV2(data.appearance, seatWithoutAppearance),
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
