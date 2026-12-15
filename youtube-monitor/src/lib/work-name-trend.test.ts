import { Timestamp } from 'firebase/firestore'
import {
	InvalidWorkNameTrendError,
	isValidWorkNameTrend,
	parseWorkNameTrendFromFirestore,
	sanitizeTrendGenres,
} from './work-name-trend'

const validTimestamp = Timestamp.fromMillis(1_700_000_000_000)

const validItem = (rank = 1) => ({
	rank,
	genre: `ジャンル${rank}`,
	count: 10 - rank,
	examples: [`作業例${rank}`],
})

describe('parseWorkNameTrendFromFirestore', () => {
	test('accepts a valid empty ranking with a valid Timestamp', () => {
		expect(
			parseWorkNameTrendFromFirestore({
				ranking: [],
				'ranked-at': validTimestamp,
			}),
		).toEqual({
			ranking: [],
			ranked_at: validTimestamp,
		})
	})

	test('accepts valid rankings and strips unexpected extra fields', () => {
		const parsed = parseWorkNameTrendFromFirestore({
			ranking: [
				{
					...validItem(1),
					extra: 'PRIVATE_EXTRA_VALUE',
				},
				validItem(2),
			],
			'ranked-at': validTimestamp,
			raw_error: 'PRIVATE_INTERNAL_ERROR',
		})

		expect(parsed).toEqual({
			ranking: [validItem(1), validItem(2)],
			ranked_at: validTimestamp,
		})
		expect(parsed).not.toHaveProperty('raw_error')
		expect(parsed.ranking[0]).not.toHaveProperty('extra')
	})

	test.each([
		['null document', null, 'invalid_document'],
		['array document', [], 'invalid_document'],
		['missing ranked-at', { ranking: [] }, 'invalid_ranked_at'],
		['null ranked-at', { ranking: [], 'ranked-at': null }, 'invalid_ranked_at'],
		[
			'plain object ranked-at',
			{ ranking: [], 'ranked-at': {} },
			'invalid_ranked_at',
		],
		[
			'string ranked-at',
			{ ranking: [], 'ranked-at': '2026-01-01T00:00:00Z' },
			'invalid_ranked_at',
		],
		['missing ranking', { 'ranked-at': validTimestamp }, 'invalid_ranking'],
		[
			'ranking null',
			{ ranking: null, 'ranked-at': validTimestamp },
			'invalid_ranking',
		],
		[
			'ranking not an array',
			{ ranking: 'PRIVATE_RAW_AI_OUTPUT', 'ranked-at': validTimestamp },
			'invalid_ranking',
		],
		[
			'ranking with 6 items',
			{
				ranking: [
					validItem(1),
					validItem(2),
					validItem(3),
					validItem(4),
					validItem(5),
					validItem(5),
				],
				'ranked-at': validTimestamp,
			},
			'ranking_too_many',
		],
		[
			'ranking containing null item',
			{ ranking: [null], 'ranked-at': validTimestamp },
			'invalid_ranking_item',
		],
		[
			'rank 0',
			{
				ranking: [{ ...validItem(1), rank: 0 }],
				'ranked-at': validTimestamp,
			},
			'invalid_rank',
		],
		[
			'rank 6',
			{
				ranking: [{ ...validItem(1), rank: 6 }],
				'ranked-at': validTimestamp,
			},
			'invalid_rank',
		],
		[
			'duplicate ranks',
			{
				ranking: [validItem(1), validItem(1)],
				'ranked-at': validTimestamp,
			},
			'duplicate_rank',
		],
		[
			'blank genre',
			{
				ranking: [{ ...validItem(1), genre: '   ' }],
				'ranked-at': validTimestamp,
			},
			'invalid_genre',
		],
		[
			'null genre',
			{
				ranking: [{ ...validItem(1), genre: null }],
				'ranked-at': validTimestamp,
			},
			'invalid_genre',
		],
		[
			'count 0',
			{
				ranking: [{ ...validItem(1), count: 0 }],
				'ranked-at': validTimestamp,
			},
			'invalid_count',
		],
		[
			'negative count',
			{
				ranking: [{ ...validItem(1), count: -2 }],
				'ranked-at': validTimestamp,
			},
			'invalid_count',
		],
		[
			'examples null',
			{
				ranking: [{ ...validItem(1), examples: null }],
				'ranked-at': validTimestamp,
			},
			'invalid_examples',
		],
		[
			'examples empty array',
			{
				ranking: [{ ...validItem(1), examples: [] }],
				'ranked-at': validTimestamp,
			},
			'invalid_examples',
		],
		[
			'examples with 6 items',
			{
				ranking: [
					{ ...validItem(1), examples: ['1', '2', '3', '4', '5', '6'] },
				],
				'ranked-at': validTimestamp,
			},
			'invalid_examples',
		],
		[
			'examples containing null',
			{
				ranking: [{ ...validItem(1), examples: [null] }],
				'ranked-at': validTimestamp,
			},
			'invalid_example_item',
		],
		[
			'examples containing blank string',
			{
				ranking: [{ ...validItem(1), examples: ['  '] }],
				'ranked-at': validTimestamp,
			},
			'invalid_example_item',
		],
		[
			'examples containing non-string',
			{
				ranking: [{ ...validItem(1), examples: ['英単語', 100] }],
				'ranked-at': validTimestamp,
			},
			'invalid_example_item',
		],
	])('rejects %s without leaking raw input', (_name, input, expectedReason) => {
		let caught: unknown
		try {
			parseWorkNameTrendFromFirestore(input)
		} catch (error) {
			caught = error
		}
		expect(caught).toBeInstanceOf(InvalidWorkNameTrendError)
		expect((caught as InvalidWorkNameTrendError).reason).toBe(expectedReason)
		expect((caught as Error).message).not.toContain('PRIVATE_RAW_AI_OUTPUT')
	})
})

describe('isValidWorkNameTrend', () => {
	test('accepts a valid WorkNameTrend object', () => {
		expect(
			isValidWorkNameTrend({
				ranking: [validItem(1)],
				ranked_at: validTimestamp,
			}),
		).toBe(true)
	})

	test.each([
		['null', null],
		['missing ranked_at', { ranking: [validItem(1)] }],
		['ranking null', { ranking: null, ranked_at: validTimestamp }],
		[
			'examples null',
			{
				ranking: [{ ...validItem(1), examples: null }],
				ranked_at: validTimestamp,
			},
		],
	])('rejects %s', (_name, value) => {
		expect(isValidWorkNameTrend(value)).toBe(false)
	})
})

describe('sanitizeTrendGenres', () => {
	test('returns empty list for malformed root or ranking without throwing', () => {
		expect(sanitizeTrendGenres(undefined)).toEqual([])
		expect(sanitizeTrendGenres(null)).toEqual([])
		expect(sanitizeTrendGenres({ ranking: null })).toEqual([])
		expect(sanitizeTrendGenres({ ranking: 'bad' })).toEqual([])
		expect(
			sanitizeTrendGenres({
				ranking: [
					null,
					{ rank: 1, genre: '語学', count: 2, examples: null },
					{ rank: 2, genre: '  ', count: 2, examples: ['a'] },
					{ rank: 3, genre: '読書', count: 0, examples: ['a'] },
				],
			}),
		).toEqual([])
	})

	test('keeps valid genres and caps to 5 genres and 5 examples', () => {
		const genres = sanitizeTrendGenres({
			ranking: [
				{
					rank: 1,
					genre: '語学',
					count: 3,
					examples: ['a', '', null, 'b', 'c', 'd', 'e', 'f'],
				},
				null,
				validItem(2),
				validItem(3),
				validItem(4),
				validItem(5),
				validItem(6),
			],
		})
		expect(genres).toHaveLength(5)
		expect(genres[0]).toEqual({
			rank: 1,
			genre: '語学',
			count: 3,
			examples: ['a', 'b', 'c', 'd', 'e'],
		})
	})
})
