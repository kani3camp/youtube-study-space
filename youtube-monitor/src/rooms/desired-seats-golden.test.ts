import { readFileSync } from 'node:fs'
import path from 'node:path'
import { deriveRoomState } from '../components/main-content-derived'
import type { Seat } from '../types/api'
import type { RoomLayout } from '../types/room-layout'

type SeatTypeCapacity = { basicSeats: number; temporaryRoomSeats: number[] }

type GoldenCase = {
	name: string
	rooms: { general: SeatTypeCapacity; member: SeatTypeCapacity }
	fixedMaxSeatsEnabled: boolean
	youtubeMembershipEnabled: boolean
	minVacancyRate: number
	numGeneralSeats: number
	numMemberSeats: number
	want: { general: number; member: number }
}

const goldenCases: GoldenCase[] = JSON.parse(
	readFileSync(
		path.resolve(
			import.meta.dirname,
			'../../../system/core/seatcapacity/testdata/desired-seats-golden.json',
		),
		'utf8',
	),
)

const roomWithSeats = (seatCount: number): RoomLayout => ({
	floor_image: '',
	font_size_ratio: 1,
	room_shape: { width: 0, height: 0 },
	seat_shape: { width: 0, height: 0 },
	partition_shapes: [],
	seats: Array.from({ length: seatCount }, (_, index) => ({
		id: index + 1,
		x: 0,
		y: 0,
		rotate: 0,
	})),
	partitions: [],
})

// 希望席数の計算が使うのは席の件数だけ。
const usedSeats = (count: number): Seat[] =>
	Array.from({ length: count }, (_, index) => ({ seat_id: index + 1 }) as Seat)

// 同じファイルを system/core/seatcapacity/seatcapacity_test.go でも読む。
// モニターが API へ送る値そのものを確かめるため、deriveRoomState を通す。
test.each(goldenCases)('desired seats match the backend: $name', (golden) => {
	const { desiredGeneralMaxSeats, desiredMemberMaxSeats } = deriveRoomState(
		{
			max_seats: 0,
			member_max_seats: 0,
			min_vacancy_rate: golden.minVacancyRate,
			youtube_membership_enabled: golden.youtubeMembershipEnabled,
			fixed_max_seats_enabled: golden.fixedMaxSeatsEnabled,
		},
		usedSeats(golden.numGeneralSeats),
		usedSeats(golden.numMemberSeats),
		{
			generalBasicRooms: [roomWithSeats(golden.rooms.general.basicSeats)],
			generalTemporaryRooms:
				golden.rooms.general.temporaryRoomSeats.map(roomWithSeats),
			memberBasicRooms: [roomWithSeats(golden.rooms.member.basicSeats)],
			memberTemporaryRooms:
				golden.rooms.member.temporaryRoomSeats.map(roomWithSeats),
		},
	)

	expect({
		general: desiredGeneralMaxSeats,
		member: desiredMemberMaxSeats,
	}).toEqual(golden.want)
})
