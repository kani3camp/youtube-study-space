import { Timestamp } from 'firebase/firestore'
import type { SystemConstants } from '../lib/firestore'
import type { ResolvedRoomConfig } from '../rooms/rooms-config'
import type { Seat } from '../types/api'
import type { RoomLayout } from '../types/room-layout'
import {
	buildLayoutPageProps,
	deriveRoomState,
	getQueryPageIndex,
	normalizePageIndex,
} from './main-content-derived'

const roomLayoutWithSeats = (seatCount: number): RoomLayout => ({
	floor_image: '',
	font_size_ratio: 1,
	room_shape: { width: 100, height: 100 },
	seat_shape: { width: 10, height: 10 },
	partition_shapes: [],
	seats: Array.from({ length: seatCount }, (_, index) => ({
		id: index + 1,
		x: 0,
		y: 0,
		rotate: 0,
	})),
	partitions: [],
})

const seatWithId = (seatId: number): Seat => ({
	seat_id: seatId,
	user_id: `user-${seatId}`,
	user_display_name: `利用者${seatId}`,
	work_name: '作業',
	entered_at: Timestamp.fromMillis(0),
	until: Timestamp.fromMillis(60_000),
	appearance: {
		schema_version: 2,
		top_bar_color: '#000000',
		num_stars: 0,
	},
	menu_code: '',
	state: 'work',
	current_state_started_at: Timestamp.fromMillis(0),
	current_state_until: Timestamp.fromMillis(60_000),
	cumulative_work_sec: 0,
	daily_cumulative_work_sec: 0,
	user_profile_image_url: '',
})

const constants = (
	overrides: Partial<SystemConstants> = {},
): SystemConstants => ({
	max_seats: 4,
	member_max_seats: 3,
	min_vacancy_rate: 0.2,
	youtube_membership_enabled: true,
	fixed_max_seats_enabled: false,
	...overrides,
})

const rooms = (): ResolvedRoomConfig => ({
	generalBasicRooms: [roomLayoutWithSeats(4)],
	generalTemporaryRooms: [roomLayoutWithSeats(2)],
	memberBasicRooms: [roomLayoutWithSeats(3)],
	memberTemporaryRooms: [roomLayoutWithSeats(2)],
})

describe('deriveRoomState', () => {
	test('keeps fixed general and member capacities at their basic room seat counts', () => {
		const allRooms = rooms()
		const state = deriveRoomState(
			constants({
				max_seats: 20,
				member_max_seats: 20,
				fixed_max_seats_enabled: true,
			}),
			Array.from({ length: 8 }, (_, index) => seatWithId(index + 1)),
			Array.from({ length: 5 }, (_, index) => seatWithId(index + 1)),
			allRooms,
		)

		expect(state.desiredGeneralMaxSeats).toBe(4)
		expect(state.desiredMemberMaxSeats).toBe(3)
		expect(state.generalLayouts).toEqual(allRooms.generalBasicRooms)
		expect(state.memberLayouts).toEqual(allRooms.memberBasicRooms)
	})

	test('derives variable desired counts and layouts independently for general and member seats', () => {
		const allRooms = rooms()
		const state = deriveRoomState(
			constants({ max_seats: 6, member_max_seats: 4 }),
			Array.from({ length: 5 }, (_, index) => seatWithId(index + 1)),
			[seatWithId(1)],
			allRooms,
		)

		expect(state.desiredGeneralMaxSeats).toBe(8)
		expect(state.generalLayouts).toEqual([
			allRooms.generalBasicRooms[0],
			allRooms.generalTemporaryRooms[0],
		])
		expect(state.desiredMemberMaxSeats).toBe(3)
		expect(state.memberLayouts).toEqual([
			allRooms.memberBasicRooms[0],
			allRooms.memberTemporaryRooms[0],
		])
	})

	test('removes member layouts and requests zero member seats while membership is disabled', () => {
		const state = deriveRoomState(
			constants({ youtube_membership_enabled: false }),
			[],
			[seatWithId(1)],
			rooms(),
		)

		expect(state.memberLayouts).toEqual([])
		expect(state.desiredMemberMaxSeats).toBe(0)
	})
})

describe('buildLayoutPageProps', () => {
	test('scopes used seats by global ID and derives display without mutating layouts', () => {
		const generalLayout = roomLayoutWithSeats(2)
		const memberLayout = roomLayoutWithSeats(2)
		const generalSeats = [seatWithId(1), seatWithId(3)]
		const memberSeats = [seatWithId(1)]
		const menuImageMap = new Map<string, string>()

		const pages = buildLayoutPageProps({
			generalLayouts: [generalLayout],
			memberLayouts: [memberLayout],
			generalSeats,
			memberSeats,
			membershipEnabled: true,
			menuImageMap,
			displayedPageIndex: 1,
		})

		expect(pages).toHaveLength(2)
		expect(pages[0]).toMatchObject({
			firstSeatId: 1,
			memberOnly: false,
			display: false,
			usedSeats: [generalSeats[0]],
		})
		expect(pages[1]).toMatchObject({
			firstSeatId: 1,
			memberOnly: true,
			display: true,
			usedSeats: memberSeats,
		})
		expect(generalLayout).not.toHaveProperty('display')
		expect(memberLayout).not.toHaveProperty('display')
	})

	test('continues seat IDs into the next room and keeps the last seat of each room', () => {
		const pages = buildLayoutPageProps({
			generalLayouts: [roomLayoutWithSeats(2), roomLayoutWithSeats(3)],
			memberLayouts: [],
			generalSeats: [1, 2, 3, 4, 5].map(seatWithId),
			memberSeats: [],
			membershipEnabled: false,
			menuImageMap: new Map(),
			displayedPageIndex: 0,
		})

		expect(
			pages.map(({ firstSeatId, usedSeats }) => ({
				firstSeatId,
				usedSeatIds: usedSeats.map((seat) => seat.seat_id),
			})),
		).toEqual([
			{ firstSeatId: 1, usedSeatIds: [1, 2] },
			{ firstSeatId: 3, usedSeatIds: [3, 4, 5] },
		])
	})
})

test.each(['1.5', '0', '-1', 'abc', ''])(
	'ignores the query page %j because it does not name a page',
	(queryPage) => {
		expect(getQueryPageIndex(queryPage, 3)).toBeUndefined()
	},
)

test('query and current page indexes are constrained to available pages', () => {
	expect(getQueryPageIndex('2', 3)).toBe(1)
	expect(getQueryPageIndex('4', 3)).toBeUndefined()
	expect(getQueryPageIndex(undefined, 3)).toBeUndefined()
	expect(normalizePageIndex(2, 3)).toBe(2)
	expect(normalizePageIndex(3, 3)).toBe(0)
	expect(normalizePageIndex(0, 0)).toBe(0)
})
