import { render } from '@testing-library/react'
import { Timestamp } from 'firebase/firestore'
import type { Seat } from '../types/api'
import type { RoomLayout } from '../types/room-layout'
import type { SeatProps } from './SeatBox'
import SeatsPage from './SeatsPage'

const seatBoxMock = vi.hoisted(() => vi.fn())

vi.mock('./SeatBox', () => ({
	default: (props: SeatProps) => {
		seatBoxMock(props)
		return (
			<div data-testid={`seat-${props.globalSeatId}`}>
				{props.processingSeat?.user_display_name ?? 'vacant'}
			</div>
		)
	},
}))

const roomLayout: RoomLayout = {
	floor_image: '',
	font_size_ratio: 1,
	room_shape: { width: 1520, height: 1000 },
	seat_shape: { width: 140, height: 100 },
	partition_shapes: [],
	seats: [
		{ id: 1, x: 0, y: 0, rotate: 0 },
		{ id: 2, x: 200, y: 0, rotate: 0 },
	],
	partitions: [],
}

const occupiedSeat: Seat = {
	seat_id: 2,
	user_id: 'user-2',
	user_display_name: '2番席の利用者',
	work_name: '読書',
	entered_at: Timestamp.fromMillis(0),
	until: Timestamp.fromMillis(3_600_000),
	appearance: {
		schema_version: 2,
		top_bar_color: '#000000',
		num_stars: 0,
	},
	menu_code: '',
	state: 'work',
	current_state_started_at: Timestamp.fromMillis(0),
	current_state_until: Timestamp.fromMillis(3_600_000),
	cumulative_work_sec: 0,
	daily_cumulative_work_sec: 0,
	user_profile_image_url: '',
}

const seatBoxProps = (globalSeatId: number): SeatProps => {
	const call = seatBoxMock.mock.calls
		.map(([props]) => props as SeatProps)
		.find((props) => props.globalSeatId === globalSeatId)
	if (!call) {
		throw new Error(`SeatBox ${globalSeatId} was not rendered`)
	}
	return call
}

describe('SeatsPage', () => {
	beforeEach(() => {
		seatBoxMock.mockClear()
		vi.useFakeTimers()
		vi.setSystemTime(10 * 60 * 1000)
	})

	afterEach(() => {
		vi.useRealTimers()
	})

	test('passes only the matching occupant to a used seat and undefined to a vacant seat', () => {
		render(
			<SeatsPage
				roomLayout={roomLayout}
				usedSeats={[occupiedSeat]}
				firstSeatId={1}
				display={true}
				memberOnly={false}
				menuImageMap={new Map()}
			/>,
		)

		expect(seatBoxProps(1)).toMatchObject({
			isUsed: false,
			processingSeat: undefined,
			minutesElapsed: 0,
		})
		expect(seatBoxProps(2)).toMatchObject({
			isUsed: true,
			processingSeat: occupiedSeat,
			minutesElapsed: 10,
		})
	})

	test('derives elapsed time, remaining time and progress from when the occupant entered', () => {
		const minute = 60_000
		vi.setSystemTime(105 * minute)
		render(
			<SeatsPage
				roomLayout={roomLayout}
				usedSeats={[
					{
						...occupiedSeat,
						entered_at: Timestamp.fromMillis(30 * minute),
						until: Timestamp.fromMillis(255 * minute),
					},
				]}
				firstSeatId={1}
				display={true}
				memberOnly={true}
				menuImageMap={new Map()}
			/>,
		)

		expect(seatBoxProps(2)).toMatchObject({
			hoursElapsed: 1,
			minutesElapsed: 75,
			hoursRemaining: 2,
			minutesRemaining: 150,
			elapsedRatio: expect.closeTo(75 / 225),
		})
	})

	test('refreshes elapsed values when the page renders again', () => {
		const props = {
			roomLayout,
			usedSeats: [occupiedSeat],
			firstSeatId: 1,
			memberOnly: false,
			menuImageMap: new Map<string, string>(),
		}
		const view = render(<SeatsPage {...props} display={true} />)
		seatBoxMock.mockClear()

		vi.setSystemTime(18 * 60 * 1000)
		view.rerender(<SeatsPage {...props} display={false} />)

		expect(seatBoxProps(2).minutesElapsed).toBe(18)
	})
})
