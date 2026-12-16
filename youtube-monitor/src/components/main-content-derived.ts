import { numSeatsOfRoomLayouts } from '../lib/common'
import { Constants } from '../lib/constants'
import type { SystemConstants } from '../lib/firestore'
import {
	buildRoomLayouts,
	desiredMaxSeatsByVacancyRate,
	desiredMemberMaxSeats,
} from '../rooms/max-seats'
import type { ResolvedRoomConfig } from '../rooms/rooms-config'
import type { Seat } from '../types/api'
import type { RoomLayout } from '../types/room-layout'
import type { LayoutPageProps } from './SeatsPage'

export type DerivedRoomState = {
	generalLayouts: RoomLayout[]
	memberLayouts: RoomLayout[]
	desiredGeneralMaxSeats: number
	desiredMemberMaxSeats: number
}

/** 表示レイアウトと希望席数を、同じ Firestore スナップショットから純粋に導出する。 */
export function deriveRoomState(
	constants: SystemConstants,
	generalSeats: Seat[],
	memberSeats: Seat[],
	allRooms: ResolvedRoomConfig,
): DerivedRoomState {
	const generalBasicRoomSeats = numSeatsOfRoomLayouts(
		allRooms.generalBasicRooms,
	)
	const memberBasicRoomSeats = numSeatsOfRoomLayouts(allRooms.memberBasicRooms)
	const desiredGeneralMaxSeats = constants.fixed_max_seats_enabled
		? generalBasicRoomSeats
		: desiredMaxSeatsByVacancyRate(
				generalSeats.length,
				constants.min_vacancy_rate,
				generalBasicRoomSeats,
				allRooms.generalTemporaryRooms,
			)
	const finalDesiredMemberMaxSeats = desiredMemberMaxSeats(
		constants.youtube_membership_enabled,
		constants.fixed_max_seats_enabled,
		memberSeats.length,
		constants.min_vacancy_rate,
		memberBasicRoomSeats,
		allRooms.memberTemporaryRooms,
	)

	return {
		generalLayouts: buildRoomLayouts(
			allRooms.generalBasicRooms,
			allRooms.generalTemporaryRooms,
			constants.max_seats,
			constants.fixed_max_seats_enabled,
		),
		memberLayouts: constants.youtube_membership_enabled
			? buildRoomLayouts(
					allRooms.memberBasicRooms,
					allRooms.memberTemporaryRooms,
					constants.member_max_seats,
					constants.fixed_max_seats_enabled,
				)
			: [],
		desiredGeneralMaxSeats,
		desiredMemberMaxSeats: finalDesiredMemberMaxSeats,
	}
}

export const getQueryPageIndex = (
	queryPage: string | string[] | undefined,
	pageCount: number,
): number | undefined => {
	const page = Number(queryPage)
	return Number.isInteger(page) && page >= 1 && page <= pageCount
		? page - 1
		: undefined
}

export const normalizePageIndex = (
	pageIndex: number,
	pageCount: number,
): number => (pageIndex >= 0 && pageIndex < pageCount ? pageIndex : 0)

type BuildLayoutPagePropsParams = {
	generalLayouts: RoomLayout[]
	memberLayouts: RoomLayout[]
	generalSeats: Seat[]
	memberSeats: Seat[]
	membershipEnabled: boolean
	menuImageMap: Map<string, string>
	displayedPageIndex: number
}

/** レイアウトと席 ID の範囲からページを組み立て、入力のレイアウトを変更しない。 */
export function buildLayoutPageProps({
	generalLayouts,
	memberLayouts,
	generalSeats,
	memberSeats,
	membershipEnabled,
	menuImageMap,
	displayedPageIndex,
}: BuildLayoutPagePropsParams): LayoutPageProps[] {
	const pages: LayoutPageProps[] = []
	const appendLayouts = (
		layouts: RoomLayout[],
		seats: Seat[],
		memberOnly: boolean,
	) => {
		let firstSeatId = 1
		for (const roomLayout of layouts) {
			const lastSeatId = firstSeatId + roomLayout.seats.length - 1
			pages.push({
				roomLayout,
				firstSeatId,
				usedSeats: seats.filter(
					(seat) => firstSeatId <= seat.seat_id && seat.seat_id <= lastSeatId,
				),
				display: pages.length === displayedPageIndex,
				memberOnly,
				menuImageMap,
			})
			firstSeatId = lastSeatId + 1
		}
	}

	appendLayouts(generalLayouts, generalSeats, false)
	if (membershipEnabled) {
		appendLayouts(memberLayouts, memberSeats, true)
	}
	return pages
}

/**
 * ページの表示時間。着席者が0人のメンバー部屋だけ短くし、一般の部屋と
 * 1人以上いるメンバー部屋は通常の時間にする。
 */
export const pageDisplayMilliseconds = (
	page: Pick<LayoutPageProps, 'memberOnly' | 'usedSeats'> | undefined,
): number => {
	const seconds =
		page?.memberOnly && page.usedSeats.length === 0
			? Constants.emptyMemberRoomPagingIntervalSeconds
			: Constants.pagingIntervalSeconds
	return seconds * 1000
}

/** 席の番号の範囲とレイアウトで、同じ部屋のページかどうかを判定する。着席状況は比べない。 */
export const isSameRoom = (a: LayoutPageProps, b: LayoutPageProps): boolean =>
	a.memberOnly === b.memberOnly &&
	a.firstSeatId === b.firstSeatId &&
	a.roomLayout === b.roomLayout
