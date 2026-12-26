import { render, screen, within } from '@testing-library/react'
import {
	type DocumentData,
	type QueryDocumentSnapshot,
	Timestamp,
} from 'firebase/firestore'
import { sampleSceneRoom } from '../dev/sample-scene-room'
import { firestoreSeatConverter } from '../lib/firestore'
import { createSeatsSnapshotHandler } from '../lib/snapshot-handlers'
import type { Seat } from '../types/api'
import type { RoomLayout } from '../types/room-layout'
import RoomPages from './RoomPages'

vi.mock('next-i18next/pages', async () =>
	(await import('../dev/test-translation')).mockTranslationModule(),
)
vi.mock('next/font/google', () => ({
	M_PLUS_Rounded_1c: () => ({ style: { fontFamily: 'rounded' } }),
	Source_Code_Pro: () => ({ style: { fontFamily: 'code' } }),
}))
vi.mock('./BottomBar', () => ({ default: () => null }))

const MINUTE_MS = 60_000

const storedSeat = (seatId: number, overrides: DocumentData = {}) => ({
	'seat-id': seatId,
	'user-id': `user-${seatId}`,
	'user-display-name': `利用者${seatId}`,
	'work-name': '読書',
	'entered-at': Timestamp.fromMillis(0),
	until: Timestamp.fromMillis(60 * MINUTE_MS),
	appearance: {
		'schema-version': 2,
		'top-bar-color': '#5BD27D',
		'num-stars': 0,
	},
	'menu-code': 'coffee',
	state: 'work',
	...overrides,
})

/** 保存された席を、本番と同じ読み取りで席の一覧にする。 */
const readSeats = (stored: DocumentData[]): Seat[] => {
	const onSeats = vi.fn<(seats: Seat[]) => void>()
	createSeatsSnapshotHandler('seats')(
		{
			docs: stored.map((data) => ({
				data: () =>
					firestoreSeatConverter.fromFirestore(
						{ data: () => data } as unknown as QueryDocumentSnapshot,
						{},
					),
			})),
		},
		onSeats,
		(error) => {
			throw error
		},
	)
	return onSeats.mock.calls[0][0]
}

const plainRoom: RoomLayout = {
	floor_image: '',
	font_size_ratio: 1,
	room_shape: { width: 1520, height: 1000 },
	seat_shape: { width: 230, height: 150 },
	partition_shapes: [],
	seats: [1, 2, 3].map((id) => ({ id, x: 300 * id, y: 0, rotate: 0 })),
	partitions: [],
}

const renderRoom = (
	seats: Seat[],
	{ memberOnly = true, roomLayout = plainRoom } = {},
) =>
	render(
		<RoomPages
			pages={[
				{
					roomLayout,
					usedSeats: seats,
					firstSeatId: 1,
					display: true,
					memberOnly,
					menuImageMap: new Map([['coffee', '/images/menu/coffee.svg']]),
				},
			]}
			currentPageIndex={0}
			seats={seats}
			workNameTrend={{ ranking: [], ranked_at: Timestamp.fromMillis(0) }}
			menuImageMap={new Map([['coffee', '/images/menu/coffee.svg']])}
		/>,
	)

const seatOf = (name: string) => {
	const seat = screen.getByText(name).closest<HTMLElement>('[data-seat-state]')
	if (!seat) {
		throw new Error(`seat of ${name} was not rendered`)
	}
	return seat
}

describe('a seat without a readable time', () => {
	beforeEach(() => {
		vi.useFakeTimers({ now: 20 * MINUTE_MS })
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
	})
	afterEach(() => {
		vi.useRealTimers()
		vi.restoreAllMocks()
	})

	test.each([
		['general', { memberOnly: false }],
		['member', { memberOnly: true }],
		['3D', { memberOnly: true, roomLayout: sampleSceneRoom }],
	])('keeps every seat of a %s room', (_, options) => {
		renderRoom(
			readSeats([
				storedSeat(1),
				storedSeat(2, { until: undefined, 'entered-at': undefined }),
				storedSeat(3, { state: 'break', 'entered-at': 'yesterday' }),
			]),
			options,
		)
		for (const seatId of [1, 2, 3]) {
			const seat = seatOf(`利用者${seatId}`)
			expect(within(seat).getByText(seatId.toString())).toBeInTheDocument()
			expect(within(seat).getByText('読書')).toBeInTheDocument()
			expect(within(seat).getByAltText('menu item')).toBeInTheDocument()
		}
	})

	test.each<[string, DocumentData, string[], boolean]>([
		['nothing missing', {}, ['20m', 'あと40m'], true],
		['no end', { until: undefined }, ['20m'], false],
		['no start', { 'entered-at': null }, ['あと40m'], false],
		['neither', { 'entered-at': null, until: 5 }, [], false],
	])(
		'shows only the times that are known: %s',
		(_, overrides, times, hasProgress) => {
			renderRoom(readSeats([storedSeat(1, overrides)]))
			const seat = within(seatOf('利用者1'))
			expect(
				seat.queryAllByText(/\d+m$/).map(({ textContent }) => textContent),
			).toEqual(times)
			expect(seat.queryByTestId('seat-time-progress') !== null).toBe(
				hasProgress,
			)
		},
	)
})
