import type { Seat, WorkNameTrend } from '../types/api'
import {
	findInvalidSystemConstantsFields,
	type SystemConstants,
} from './firestore'
import { MonitorConfigMissingError } from './monitor-access-issues'
import { InvalidSeatAppearanceError } from './seat-appearance-schema'
import {
	InvalidWorkNameTrendError,
	isValidWorkNameTrend,
} from './work-name-trend'

type ConstantsSnapshotLike = {
	exists: () => boolean
	data: () => SystemConstants | undefined
}

type WorkNameTrendSnapshotLike = {
	docs: { data: () => WorkNameTrend }[]
}

/**
 * `config/constants` のスナップショットを検証して通知する。
 * ドキュメントが存在しない場合は、不完全な値で最大席数を判断しないよう、
 * 'firestore-config-missing' に分類されるエラーを onReadError に通知する。原因は console にも出す。
 * 必須項目の欠落や型の不一致も、可変席数モードなどの別の設定と取り違えないようエラーとして通知する。
 * data() は 1 回だけ読む。
 */
export const handleConstantsSnapshot = (
	snapshot: ConstantsSnapshotLike,
	onConstants: (constants: SystemConstants) => void,
	onReadError: (error: unknown) => void,
): void => {
	const constants = snapshot.exists() ? snapshot.data() : undefined
	if (constants === undefined) {
		const error = new MonitorConfigMissingError(
			"Firestore document 'config/constants' does not exist.",
		)
		console.error(error.message)
		onReadError(error)
		return
	}
	const invalidFields = findInvalidSystemConstantsFields(constants)
	if (invalidFields.length > 0) {
		const error = new Error(
			`Firestore document 'config/constants' has missing or malformed fields: ${invalidFields.join(', ')}`,
		)
		console.error(error.message)
		onReadError(error)
		return
	}
	onConstants(constants)
}

/**
 * `work-name-trend` コレクションのスナップショットを検証して通知する。
 * 0 件または不正なドキュメントの場合は直前の正常な表示を維持するため通知せず無視する。
 * 複数件の場合は例外を投げず onReadError に通知する。
 */
export const handleWorkNameTrendSnapshot = (
	snapshot: WorkNameTrendSnapshotLike,
	onWorkNameTrend: (workNameTrend: WorkNameTrend) => void,
	onReadError: (error: unknown) => void,
): void => {
	if (snapshot.docs.length === 0) {
		return
	}
	if (snapshot.docs.length > 1) {
		const error = new Error(
			`Found ${snapshot.docs.length} work name trend documents in Firestore, but only one is expected. Please ensure that only one document exists in the 'work-name-trend' collection.`,
		)
		console.error(error.message)
		onReadError(error)
		return
	}
	let workNameTrend: WorkNameTrend
	try {
		workNameTrend = snapshot.docs[0].data()
	} catch (error) {
		const reason =
			error instanceof InvalidWorkNameTrendError ? error.reason : 'read_error'
		console.warn(`Ignored malformed work-name-trend snapshot (${reason})`)
		return
	}
	if (!isValidWorkNameTrend(workNameTrend)) {
		console.warn('Ignored malformed work-name-trend snapshot (invalid_shape)')
		return
	}
	onWorkNameTrend(workNameTrend)
}

type SeatsSnapshotLike = {
	docs: { data: () => Seat }[]
}

/**
 * `seats` / `member-seats` コレクションのスナップショットを、座席配列に変換して通知する関数を作る。
 * onSnapshot の next コールバック内の例外はエラーコールバックに転送されないため、
 * data() が例外を投げた場合は onReadError に通知する。
 * 外見や時刻が読めない席は、人数と席番号が変わらないよう、それらなしで残す。席番号と理由は、
 * 読めない間に1回だけ console に出す。
 */
export const createSeatsSnapshotHandler = (
	collectionName: 'seats' | 'member-seats',
) => {
	let reportedProblems = new Set<string>()

	return (
		snapshot: SeatsSnapshotLike,
		onSeats: (seats: Seat[]) => void,
		onReadError: (error: unknown) => void,
	): void => {
		const problems = new Set<string>()
		const report = (seat: Seat, problem: string) => {
			const message = `Showing ${collectionName}/${seat.seat_id} without its ${problem}`
			if (!reportedProblems.has(message)) {
				console.error(message)
			}
			problems.add(message)
		}
		const readWithoutAppearance = (doc: { data: () => Seat }): Seat => {
			try {
				return doc.data()
			} catch (error) {
				if (!(error instanceof InvalidSeatAppearanceError)) {
					throw error
				}
				const { seat, issue } = error
				report(seat, `appearance (${issue})`)
				return seat
			}
		}
		const readSeat = (doc: { data: () => Seat }): Seat => {
			const seat = readWithoutAppearance(doc)
			const missingTimes = [
				seat.entered_at === null && 'entered-at',
				seat.until === null && 'until',
			].filter(Boolean)
			if (missingTimes.length > 0) {
				report(seat, `time (${missingTimes.join(', ')})`)
			}
			return seat
		}

		let seats: Seat[]
		try {
			seats = snapshot.docs.map(readSeat)
		} catch (error) {
			console.error('failed to read seats snapshot', error)
			onReadError(error)
			return
		}
		reportedProblems = problems
		onSeats(seats)
	}
}
