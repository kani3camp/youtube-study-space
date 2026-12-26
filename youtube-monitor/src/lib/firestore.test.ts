import {
	type QueryDocumentSnapshot,
	type SnapshotOptions,
	Timestamp,
} from 'firebase/firestore'
import type { Seat } from '../types/api'
import {
	firestoreMenuConverter,
	firestoreSeatConverter,
	firestoreWorkNameTrendConverter,
} from './firestore'
import { InvalidSeatAppearanceError } from './seat-appearance-schema'
import { InvalidWorkNameTrendError } from './work-name-trend'

const timestamp = Timestamp.fromMillis(0)

function snapshotWith(data: Record<string, unknown>): QueryDocumentSnapshot {
	return {
		data: vi.fn(() => data),
	} as unknown as QueryDocumentSnapshot
}

function firestoreSeatWithAppearance(appearance: unknown) {
	return {
		'seat-id': 1,
		'user-id': 'user-1',
		'user-display-name': 'ユーザー',
		'work-name': '作業',
		'entered-at': timestamp,
		until: timestamp,
		appearance,
		'menu-code': '',
		state: 'work',
		'current-state-started-at': timestamp,
		'current-state-until': timestamp,
		'cumulative-work-sec': 0,
		'daily-cumulative-work-sec': 0,
		'user-profile-image-url': '',
	}
}

const canonicalAppearance = {
	'schema-version': 2,
	'top-bar-color': '#ABCDEF',
	'num-stars': 3,
}

describe('firestoreSeatConverter SeatAppearance V2 contract', () => {
	test('reads V2 canonical fields', () => {
		const seat = firestoreSeatConverter.fromFirestore(
			snapshotWith(firestoreSeatWithAppearance(canonicalAppearance)),
			{} as SnapshotOptions,
		)

		expect(seat.appearance).toEqual({
			schema_version: 2,
			top_bar_color: '#ABCDEF',
			num_stars: 3,
		})
	})

	// ランク機能の終了前に保存された席のデータは、rank・rank-visible を持つ。値がどうであれ表示には使わない。
	test.each([
		{ rank: 10, 'rank-visible': true },
		{ rank: 1, 'rank-visible': false },
		{ rank: 'R3', 'rank-visible': 'yes' },
		{ rank: null, 'rank-visible': null },
	])('ignores the retired rank fields (%o)', (retired) => {
		const seat = firestoreSeatConverter.fromFirestore(
			snapshotWith(
				firestoreSeatWithAppearance({ ...canonicalAppearance, ...retired }),
			),
			{} as SnapshotOptions,
		)

		expect(seat.appearance).toEqual({
			schema_version: 2,
			top_bar_color: '#ABCDEF',
			num_stars: 3,
		})
	})

	test('reads a V2 appearance written without the retired rank fields', () => {
		const seat = firestoreSeatConverter.fromFirestore(
			snapshotWith(firestoreSeatWithAppearance(canonicalAppearance)),
			{} as SnapshotOptions,
		)

		expect(seat.appearance).not.toHaveProperty('rank')
		expect(seat.appearance).not.toHaveProperty('rank_visible')
	})

	test('ignores Release 1 legacy fields on a V2 document', () => {
		const seat = firestoreSeatConverter.fromFirestore(
			snapshotWith(
				firestoreSeatWithAppearance({
					...canonicalAppearance,
					'color-code1': '#111111',
					'color-code2': '#222222',
					'color-gradient-enabled': true,
				}),
			),
			{} as SnapshotOptions,
		)

		expect(seat.appearance).toEqual({
			schema_version: 2,
			top_bar_color: '#ABCDEF',
			num_stars: 3,
		})
	})

	test.each([undefined, null])(
		'rejects a missing appearance instead of using a V1 fallback (%s)',
		(appearance) => {
			expect(() =>
				firestoreSeatConverter.fromFirestore(
					snapshotWith(firestoreSeatWithAppearance(appearance)),
					{} as SnapshotOptions,
				),
			).toThrow('expected schema-version 2')
		},
	)

	test('rejects an unsupported schema-version instead of falling back', () => {
		expect(() =>
			firestoreSeatConverter.fromFirestore(
				snapshotWith(
					firestoreSeatWithAppearance({
						...canonicalAppearance,
						'schema-version': 3,
						'color-code1': '#111111',
					}),
				),
				{} as SnapshotOptions,
			),
		).toThrow('Unsupported SeatAppearance schema-version 3')
	})

	test.each([
		{ name: 'top-bar-color', patch: { 'top-bar-color': undefined } },
		{ name: 'num-stars', patch: { 'num-stars': undefined } },
	])('rejects a malformed V2 appearance missing $name', ({ patch }) => {
		expect(() =>
			firestoreSeatConverter.fromFirestore(
				snapshotWith(
					firestoreSeatWithAppearance({
						...canonicalAppearance,
						...patch,
					}),
				),
				{} as SnapshotOptions,
			),
		).toThrow('Malformed SeatAppearance V2 for seat 1')
	})

	const readError = (data: Record<string, unknown>): unknown => {
		try {
			firestoreSeatConverter.fromFirestore(
				snapshotWith(data),
				{} as SnapshotOptions,
			)
		} catch (error) {
			return error
		}
		return undefined
	}

	test.each([
		['a missing appearance', undefined, 'unsupported_version'],
		[
			'an unknown version',
			{ ...canonicalAppearance, 'schema-version': 3 },
			'unsupported_version',
		],
		[
			'a version that cannot be converted to a string',
			{ ...canonicalAppearance, 'schema-version': { toString: 'v3' } },
			'unsupported_version',
		],
		[
			'malformed stars',
			{ ...canonicalAppearance, 'num-stars': '3' },
			'malformed_fields',
		],
	])(
		'tells %s apart from other failures and keeps the rest of the seat',
		(_, appearance, issue) => {
			const error = readError(firestoreSeatWithAppearance(appearance))
			expect(error).toBeInstanceOf(InvalidSeatAppearanceError)
			expect(error).toMatchObject({ issue, seat: baseSeat(null) })
		},
	)

	test.each([
		['seat-id', '1'],
		['seat-id', { toString: '1' }],
		['seat-id', 0],
		['seat-id', -1],
	])(
		'does not treat a seat as readable without its appearance when %s is %j',
		(field, value) => {
			const error = readError({
				...firestoreSeatWithAppearance(undefined),
				[field]: value,
			})
			expect(error).toBeInstanceOf(Error)
			expect(error).not.toBeInstanceOf(InvalidSeatAppearanceError)
		},
	)

	test.each([
		['entered-at', 'entered_at', undefined],
		['entered-at', 'entered_at', 'yesterday'],
		['until', 'until', undefined],
		['until', 'until', { seconds: 1, nanoseconds: 0 }],
	])(
		'keeps a seat whose %s is unreadable, with or without its appearance',
		(field, property, value) => {
			const stored = firestoreSeatWithAppearance(canonicalAppearance)
			const seat = firestoreSeatConverter.fromFirestore(
				snapshotWith({ ...stored, [field]: value }),
				{} as SnapshotOptions,
			)
			expect(seat).toMatchObject({
				seat_id: 1,
				[property]: null,
				appearance: { num_stars: 3 },
			})
			expect(
				readError({ ...stored, [field]: value, appearance: undefined }),
			).toMatchObject({
				seat: { seat_id: 1, [property]: null, appearance: null },
			})
		},
	)

	test('writes only V2 canonical fields', () => {
		const written = firestoreSeatConverter.toFirestore(
			baseSeat({
				schema_version: 2,
				top_bar_color: '#ABCDEF',
				num_stars: 3,
			}),
		)

		expect(written.appearance).toEqual(canonicalAppearance)
		expect(written.appearance).not.toHaveProperty('rank')
		expect(written.appearance).not.toHaveProperty('rank-visible')
		expect(written.appearance).not.toHaveProperty('color-code1')
		expect(written.appearance).not.toHaveProperty('color-code2')
		expect(written.appearance).not.toHaveProperty('color-gradient-enabled')
		expect(written).not.toHaveProperty('break-work-name')
	})
})

function baseSeat(appearance: Seat['appearance']): Seat {
	return {
		seat_id: 1,
		user_id: 'user-1',
		user_display_name: 'ユーザー',
		work_name: '作業',
		entered_at: timestamp,
		until: timestamp,
		appearance,
		menu_code: '',
		state: 'work',
		current_state_started_at: timestamp,
		current_state_until: timestamp,
		cumulative_work_sec: 0,
		daily_cumulative_work_sec: 0,
		user_profile_image_url: '',
	}
}

test('Seat.state is the work/break literal union shared with the backend', () => {
	expectTypeOf<Seat['state']>().toEqualTypeOf<'work' | 'break'>()
})

test('a seat without names is read with empty names', () => {
	const {
		'user-display-name': _displayName,
		'work-name': _workName,
		...withoutNames
	} = firestoreSeatWithAppearance(canonicalAppearance)
	expect(
		firestoreSeatConverter.fromFirestore(
			snapshotWith(withoutNames),
			{} as SnapshotOptions,
		),
	).toMatchObject({ user_display_name: '', work_name: '' })
})

test.each([
	[null, ''],
	[100, '100'],
])('names of %s in a seat are read as text', (value, expected) => {
	expect(
		firestoreSeatConverter.fromFirestore(
			snapshotWith({
				...firestoreSeatWithAppearance(canonicalAppearance),
				'user-display-name': value,
				'work-name': value,
			}),
			{} as SnapshotOptions,
		),
	).toMatchObject({ user_display_name: expected, work_name: expected })
})

test.each([
	[undefined, ''],
	[null, ''],
	[100, '100'],
])('a menu name of %s is read as text', (name, expected) => {
	expect(
		firestoreMenuConverter.fromFirestore(
			snapshotWith({ code: 'coffee', name }),
			{} as SnapshotOptions,
		),
	).toEqual({ code: 'coffee', name: expected, image: '' })
})

describe('firestoreWorkNameTrendConverter validation contract', () => {
	test('reads a valid work name trend document', () => {
		const trend = firestoreWorkNameTrendConverter.fromFirestore(
			snapshotWith({
				ranking: [
					{
						rank: 1,
						genre: '語学',
						count: 2,
						examples: ['英単語', 'リスニング'],
					},
				],
				'ranked-at': timestamp,
			}),
			{} as SnapshotOptions,
		)

		expect(trend).toEqual({
			ranking: [
				{
					rank: 1,
					genre: '語学',
					count: 2,
					examples: ['英単語', 'リスニング'],
				},
			],
			ranked_at: timestamp,
		})
	})

	test('reads an empty ranking array when ranked-at is a valid Timestamp', () => {
		const trend = firestoreWorkNameTrendConverter.fromFirestore(
			snapshotWith({ ranking: [], 'ranked-at': timestamp }),
			{} as SnapshotOptions,
		)

		expect(trend).toEqual({ ranking: [], ranked_at: timestamp })
	})

	test.each([
		['ranking null', { ranking: null, 'ranked-at': timestamp }],
		[
			'examples null',
			{
				ranking: [{ rank: 1, genre: '語学', count: 2, examples: null }],
				'ranked-at': timestamp,
			},
		],
		[
			'genre null',
			{
				ranking: [{ rank: 1, genre: null, count: 2, examples: ['英単語'] }],
				'ranked-at': timestamp,
			},
		],
		[
			'non-string example',
			{
				ranking: [
					{ rank: 1, genre: '語学', count: 2, examples: ['英単語', 100] },
				],
				'ranked-at': timestamp,
			},
		],
		['missing ranked-at', { ranking: [] }],
	])('rejects malformed document (%s)', (_name, data) => {
		expect(() =>
			firestoreWorkNameTrendConverter.fromFirestore(
				snapshotWith(data),
				{} as SnapshotOptions,
			),
		).toThrow(InvalidWorkNameTrendError)
	})
})
