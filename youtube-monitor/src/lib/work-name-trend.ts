import { Timestamp } from 'firebase/firestore'
import type { WorkNameTrend } from '../types/api'

export const MAX_TREND_GENRES = 5
export const MIN_TREND_RANK = 1
export const MAX_TREND_RANK = 5
export const MIN_TREND_COUNT = 1
export const MIN_TREND_EXAMPLES = 1
export const MAX_TREND_EXAMPLES = 5

export type WorkNameTrendRankingItem = WorkNameTrend['ranking'][number]

export type WorkNameTrendValidationReason =
	| 'invalid_document'
	| 'invalid_ranked_at'
	| 'invalid_ranking'
	| 'ranking_too_many'
	| 'invalid_ranking_item'
	| 'invalid_rank'
	| 'duplicate_rank'
	| 'invalid_genre'
	| 'invalid_count'
	| 'invalid_examples'
	| 'invalid_example_item'

/**
 * Firestore の work-name-trend ドキュメント検証失敗を表すエラー。
 * メッセージには生データを含めず、固定の失敗分類だけを保持する。
 */
export class InvalidWorkNameTrendError extends Error {
	readonly reason: WorkNameTrendValidationReason

	constructor(reason: WorkNameTrendValidationReason) {
		super(`Invalid work-name-trend document: ${reason}`)
		this.name = 'InvalidWorkNameTrendError'
		this.reason = reason
	}
}

const isPlainRecord = (value: unknown): value is Record<string, unknown> =>
	typeof value === 'object' && value !== null && !Array.isArray(value)

const isNonBlankString = (value: unknown): value is string =>
	typeof value === 'string' && value.trim().length > 0

export const isFirestoreTimestamp = (value: unknown): value is Timestamp => {
	if (value instanceof Timestamp) {
		return true
	}
	if (!isPlainRecord(value)) {
		return false
	}
	return (
		typeof value.seconds === 'number' &&
		Number.isFinite(value.seconds) &&
		typeof value.nanoseconds === 'number' &&
		Number.isFinite(value.nanoseconds) &&
		typeof value.toDate === 'function'
	)
}

const validateRankingArray = (
	rawRanking: unknown,
): WorkNameTrend['ranking'] => {
	if (!Array.isArray(rawRanking)) {
		throw new InvalidWorkNameTrendError('invalid_ranking')
	}
	if (rawRanking.length > MAX_TREND_GENRES) {
		throw new InvalidWorkNameTrendError('ranking_too_many')
	}

	const seenRanks = new Set<number>()
	const validated: WorkNameTrend['ranking'] = []

	for (const item of rawRanking) {
		if (!isPlainRecord(item)) {
			throw new InvalidWorkNameTrendError('invalid_ranking_item')
		}
		const { rank, genre, count, examples } = item

		if (
			typeof rank !== 'number' ||
			!Number.isInteger(rank) ||
			rank < MIN_TREND_RANK ||
			rank > MAX_TREND_RANK
		) {
			throw new InvalidWorkNameTrendError('invalid_rank')
		}
		if (seenRanks.has(rank)) {
			throw new InvalidWorkNameTrendError('duplicate_rank')
		}
		seenRanks.add(rank)

		if (!isNonBlankString(genre)) {
			throw new InvalidWorkNameTrendError('invalid_genre')
		}
		if (
			typeof count !== 'number' ||
			!Number.isInteger(count) ||
			count < MIN_TREND_COUNT
		) {
			throw new InvalidWorkNameTrendError('invalid_count')
		}
		if (
			!Array.isArray(examples) ||
			examples.length < MIN_TREND_EXAMPLES ||
			examples.length > MAX_TREND_EXAMPLES
		) {
			throw new InvalidWorkNameTrendError('invalid_examples')
		}
		const validatedExamples: string[] = []
		for (const example of examples) {
			if (!isNonBlankString(example)) {
				throw new InvalidWorkNameTrendError('invalid_example_item')
			}
			validatedExamples.push(example)
		}

		validated.push({
			rank,
			genre,
			count,
			examples: validatedExamples,
		})
	}

	return validated
}

/**
 * Firestore の生ドキュメントを検証し、安全な WorkNameTrend へ変換する。
 * スキーマ不一致や不正値が含まれる場合は InvalidWorkNameTrendError を投げる。
 */
export const parseWorkNameTrendFromFirestore = (
	data: unknown,
): WorkNameTrend => {
	if (!isPlainRecord(data)) {
		throw new InvalidWorkNameTrendError('invalid_document')
	}
	const rankedAt = data['ranked-at']
	if (!isFirestoreTimestamp(rankedAt)) {
		throw new InvalidWorkNameTrendError('invalid_ranked_at')
	}
	const ranking = validateRankingArray(data.ranking)
	return {
		ranking,
		ranked_at: rankedAt,
	}
}

/**
 * 変換済み WorkNameTrend オブジェクトがランタイム契約を満たすか検証する。
 */
export const isValidWorkNameTrend = (
	value: unknown,
): value is WorkNameTrend => {
	if (!isPlainRecord(value)) {
		return false
	}
	if (!isFirestoreTimestamp(value.ranked_at)) {
		return false
	}
	try {
		validateRankingArray(value.ranking)
		return true
	} catch {
		return false
	}
}

/**
 * 描画層（TrendBoard）向けの防御的サニタイズ。
 * 不正な props が直接渡されても例外を投げず、安全なジャンル配列だけを返す。
 */
export const sanitizeTrendGenres = (
	workNameTrend: unknown,
): WorkNameTrend['ranking'] => {
	if (!isPlainRecord(workNameTrend) || !Array.isArray(workNameTrend.ranking)) {
		return []
	}

	const sanitized: WorkNameTrend['ranking'] = []
	for (const item of workNameTrend.ranking) {
		if (sanitized.length >= MAX_TREND_GENRES) {
			break
		}
		if (!isPlainRecord(item)) {
			continue
		}
		const { rank, genre, count, examples } = item
		if (
			!isNonBlankString(genre) ||
			typeof count !== 'number' ||
			!Number.isInteger(count) ||
			count < MIN_TREND_COUNT ||
			!Array.isArray(examples)
		) {
			continue
		}
		const validExamples = examples.filter(isNonBlankString)
		if (validExamples.length === 0) {
			continue
		}
		sanitized.push({
			rank:
				typeof rank === 'number' && Number.isInteger(rank)
					? rank
					: sanitized.length + 1,
			genre,
			count,
			examples: validExamples.slice(0, MAX_TREND_EXAMPLES),
		})
	}
	return sanitized
}
