import { Timestamp } from 'firebase/firestore'
import type { Seat, WorkNameTrend } from '../types/api'
import type { SystemConstants } from './firestore'
import { classifyMonitorFirestoreError } from './monitor-firestore-access'
import { InvalidSeatAppearanceError } from './seat-appearance-schema'
import {
	createSeatsSnapshotHandler,
	handleConstantsSnapshot,
	handleWorkNameTrendSnapshot,
} from './snapshot-handlers'
import { InvalidWorkNameTrendError } from './work-name-trend'

const constants: SystemConstants = {
	max_seats: 10,
	member_max_seats: 5,
	min_vacancy_rate: 0.2,
	youtube_membership_enabled: true,
	fixed_max_seats_enabled: false,
}

const trend = (): WorkNameTrend => ({
	ranking: [],
	ranked_at: Timestamp.fromMillis(0),
})

describe('handleConstantsSnapshot', () => {
	beforeEach(() => {
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
	})
	test('reports a missing config/constants document as a read error without notifying constants', () => {
		const onConstants = vi.fn()
		const onReadError = vi.fn()

		handleConstantsSnapshot(
			{ exists: () => false, data: () => undefined },
			onConstants,
			onReadError,
		)

		expect(onConstants).not.toHaveBeenCalled()
		expect(onReadError).toHaveBeenCalledTimes(1)
		expect(classifyMonitorFirestoreError(onReadError.mock.calls[0][0])).toBe(
			'firestore-config-missing',
		)
		expect(console.error).toHaveBeenCalledOnce()
	})

	test('notifies the constants of an existing document and reads data once', () => {
		const data = vi.fn(() => constants)
		const onConstants = vi.fn()
		const onReadError = vi.fn()

		handleConstantsSnapshot(
			{ exists: () => true, data },
			onConstants,
			onReadError,
		)

		expect(onConstants).toHaveBeenCalledWith(constants)
		expect(onReadError).not.toHaveBeenCalled()
		expect(data).toHaveBeenCalledTimes(1)
	})

	test.each([
		['max_seats', undefined],
		['max_seats', '10'],
		['max_seats', 10.5],
		['member_max_seats', undefined],
		['member_max_seats', null],
		['min_vacancy_rate', undefined],
		['min_vacancy_rate', Number.NaN],
		['youtube_membership_enabled', undefined],
		['youtube_membership_enabled', 'true'],
		['fixed_max_seats_enabled', undefined],
		['fixed_max_seats_enabled', 0],
	])('reports %s of %j as a read error naming the field', (field, value) => {
		const onConstants = vi.fn()
		const onReadError = vi.fn()

		handleConstantsSnapshot(
			{
				exists: () => true,
				data: () => ({ ...constants, [field]: value }),
			},
			onConstants,
			onReadError,
		)

		expect(onConstants).not.toHaveBeenCalled()
		expect(onReadError).toHaveBeenCalledOnce()
		expect(onReadError.mock.calls[0][0].message).toMatch(
			new RegExp(`fields: ${field}$`),
		)
	})
})

describe('handleWorkNameTrendSnapshot', () => {
	beforeEach(() => {
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
	})
	test('routes multiple documents to the read error handler instead of throwing', () => {
		const onWorkNameTrend = vi.fn()
		const onReadError = vi.fn()

		expect(() =>
			handleWorkNameTrendSnapshot(
				{ docs: [{ data: trend }, { data: trend }] },
				onWorkNameTrend,
				onReadError,
			),
		).not.toThrow()

		expect(onWorkNameTrend).not.toHaveBeenCalled()
		expect(onReadError).toHaveBeenCalledTimes(1)
		expect(onReadError.mock.calls[0][0]).toBeInstanceOf(Error)
		expect(console.error).toHaveBeenCalledOnce()
	})

	test('notifies the single document', () => {
		const value = trend()
		const onWorkNameTrend = vi.fn()
		const onReadError = vi.fn()

		handleWorkNameTrendSnapshot(
			{ docs: [{ data: () => value }] },
			onWorkNameTrend,
			onReadError,
		)

		expect(onWorkNameTrend).toHaveBeenCalledWith(value)
		expect(onReadError).not.toHaveBeenCalled()
	})

	test('keeps the previous value when the collection is empty', () => {
		const onWorkNameTrend = vi.fn()
		const onReadError = vi.fn()

		handleWorkNameTrendSnapshot({ docs: [] }, onWorkNameTrend, onReadError)

		expect(onWorkNameTrend).not.toHaveBeenCalled()
		expect(onReadError).not.toHaveBeenCalled()
	})

	test('ignores a malformed document error without overwriting state or triggering a fatal read error', () => {
		const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
		const onWorkNameTrend = vi.fn()
		const onReadError = vi.fn()

		expect(() =>
			handleWorkNameTrendSnapshot(
				{
					docs: [
						{
							data: () => {
								throw new InvalidWorkNameTrendError('invalid_examples')
							},
						},
					],
				},
				onWorkNameTrend,
				onReadError,
			),
		).not.toThrow()

		expect(onWorkNameTrend).not.toHaveBeenCalled()
		expect(onReadError).not.toHaveBeenCalled()
		expect(warn).toHaveBeenCalledWith(
			'Ignored malformed work-name-trend snapshot (invalid_examples)',
		)
	})

	test.each([
		['ranking null', { ranking: null, ranked_at: Timestamp.fromMillis(0) }],
		[
			'examples null',
			{
				ranking: [{ rank: 1, genre: '語学', count: 2, examples: null }],
				ranked_at: Timestamp.fromMillis(0),
			},
		],
		[
			'missing ranked_at',
			{
				ranking: [{ rank: 1, genre: '語学', count: 2, examples: ['英単語'] }],
			},
		],
	])(
		'ignores malformed snapshot payload (%s) without overwriting state or calling onReadError',
		(_name, malformed) => {
			const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
			const onWorkNameTrend = vi.fn()
			const onReadError = vi.fn()

			expect(() =>
				handleWorkNameTrendSnapshot(
					{
						docs: [{ data: () => malformed as unknown as WorkNameTrend }],
					},
					onWorkNameTrend,
					onReadError,
				),
			).not.toThrow()

			expect(onWorkNameTrend).not.toHaveBeenCalled()
			expect(onReadError).not.toHaveBeenCalled()
			expect(warn).toHaveBeenCalledOnce()
		},
	)
})

describe('createSeatsSnapshotHandler', () => {
	test('notifies the converted seats', () => {
		const seat = { seat_id: 1 } as Seat
		const onSeats = vi.fn()
		const onReadError = vi.fn()
		createSeatsSnapshotHandler('seats')(
			{ docs: [{ data: () => seat }] },
			onSeats,
			onReadError,
		)
		expect(onSeats).toHaveBeenCalledWith([seat])
		expect(onReadError).not.toHaveBeenCalled()
	})

	test('routes a conversion failure to the read error handler instead of throwing', () => {
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
		const failure = new Error('unsupported seat schema')
		const onSeats = vi.fn()
		const onReadError = vi.fn()
		expect(() =>
			createSeatsSnapshotHandler('seats')(
				{
					docs: [
						{
							data: () => {
								throw failure
							},
						},
					],
				},
				onSeats,
				onReadError,
			),
		).not.toThrow()
		expect(onSeats).not.toHaveBeenCalled()
		expect(onReadError).toHaveBeenCalledWith(failure)
	})

	const readable = (seatId: number) => ({
		data: () => ({ seat_id: seatId }) as Seat,
	})
	const withoutAppearance = (seatId: number) => ({
		data: (): Seat => {
			throw new InvalidSeatAppearanceError(
				'Unsupported SeatAppearance',
				'unsupported_version',
				{ seat_id: seatId, appearance: null } as Seat,
			)
		},
	})

	test('keeps a seat whose appearance alone is unreadable, in its place', () => {
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
		const onSeats = vi.fn()
		const onReadError = vi.fn()
		createSeatsSnapshotHandler('member-seats')(
			{ docs: [readable(1), withoutAppearance(2), readable(3)] },
			onSeats,
			onReadError,
		)
		expect(onSeats).toHaveBeenCalledExactlyOnceWith([
			{ seat_id: 1 },
			{ seat_id: 2, appearance: null },
			{ seat_id: 3 },
		])
		expect(onReadError).not.toHaveBeenCalled()
	})

	test('reports an unreadable time once until the seat becomes readable or vacant', () => {
		const consoleError = vi
			.spyOn(console, 'error')
			.mockImplementation(() => undefined)
		const handle = createSeatsSnapshotHandler('member-seats')
		const withoutUntil = {
			data: () => ({ seat_id: 2, until: null }) as Seat,
		}
		for (let i = 0; i < 100; i++) {
			handle({ docs: [readable(1), withoutUntil] }, vi.fn(), vi.fn())
		}
		expect(consoleError.mock.calls).toEqual([
			['Showing member-seats/2 without its time (until)'],
		])
		handle({ docs: [readable(1)] }, vi.fn(), vi.fn())
		handle({ docs: [withoutUntil] }, vi.fn(), vi.fn())
		expect(consoleError).toHaveBeenCalledTimes(2)
	})

	test('reports an unreadable appearance once until the seat becomes readable or vacant', () => {
		const consoleError = vi
			.spyOn(console, 'error')
			.mockImplementation(() => undefined)
		const handle = createSeatsSnapshotHandler('seats')
		const reportsAfter = (docs: { data: () => Seat }[]) => {
			consoleError.mockClear()
			handle({ docs }, vi.fn(), vi.fn())
			return consoleError.mock.calls
		}
		const report = (seatId: number) => [
			`Showing seats/${seatId} without its appearance (unsupported_version)`,
		]

		expect(reportsAfter([withoutAppearance(2)])).toEqual([report(2)])
		expect(reportsAfter([withoutAppearance(2), readable(1)])).toEqual([])
		expect(reportsAfter([withoutAppearance(2), withoutAppearance(3)])).toEqual([
			report(3),
		])
		expect(reportsAfter([readable(2)])).toEqual([])
		expect(reportsAfter([withoutAppearance(2), withoutAppearance(3)])).toEqual([
			report(2),
			report(3),
		])
	})
})
