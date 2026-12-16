import {
	collection,
	doc,
	getFirestore,
	onSnapshot,
	orderBy,
	query,
	Timestamp,
} from 'firebase/firestore'
import { useCallback, useEffect, useRef, useState } from 'react'
import {
	firestoreConstantsConverter,
	firestoreMenuConverter,
	firestoreSeatConverter,
	firestoreWorkNameTrendConverter,
	getFirebaseApp,
	type SystemConstants,
} from '../lib/firestore'
import {
	classifyMonitorFirestoreError,
	type MonitorFirestoreIssue,
} from '../lib/monitor-firestore-access'
import {
	handleConstantsSnapshot,
	handleSeatsSnapshot,
	handleWorkNameTrendSnapshot,
} from '../lib/snapshot-handlers'
import type { Menu, Seat, WorkNameTrend } from '../types/api'

export const MONITOR_FIRESTORE_RETRY_BASE_DELAY_MS = 1_000
export const MONITOR_FIRESTORE_RETRY_MAX_DELAY_MS = 30_000
const MONITOR_FIRESTORE_SUBSCRIPTION_COUNT = 5
const RETRYABLE_FIRESTORE_CODES = new Set([
	'aborted',
	'deadline-exceeded',
	'internal',
	'resource-exhausted',
	'unavailable',
	'unknown',
])

export type MonitorFirestoreData = {
	menuItems: Menu[]
	generalSeats: Seat[]
	memberSeats: Seat[]
	constants: SystemConstants | undefined
	workNameTrend: WorkNameTrend
}

export type MonitorFirestoreState = MonitorFirestoreData & {
	readFailure: MonitorFirestoreIssue | null
	onReadError: (error: unknown) => void
}

export const getMonitorFirestoreRetryDelay = (retryAttempt: number): number =>
	Math.min(
		MONITOR_FIRESTORE_RETRY_BASE_DELAY_MS * 2 ** retryAttempt,
		MONITOR_FIRESTORE_RETRY_MAX_DELAY_MS,
	)

/** 権限・設定・データの不整合は自動再購読せず、一時的な障害だけを再試行する。 */
export const shouldRetryMonitorFirestoreRead = (error: unknown): boolean =>
	typeof error === 'object' &&
	error !== null &&
	'code' in error &&
	typeof error.code === 'string' &&
	RETRYABLE_FIRESTORE_CODES.has(error.code)

/**
 * 配信画面が必要とする 5 系統の Firestore 購読を一括管理する。
 * 一時障害では全購読を止めて指数バックオフで張り直し、全購読の正常な
 * スナップショットを受け取ってからエラー表示を解除する。
 */
export function useMonitorFirestoreData(): MonitorFirestoreState {
	const [menuItems, setMenuItems] = useState<Menu[]>([])
	const [generalSeats, setGeneralSeats] = useState<Seat[]>([])
	const [memberSeats, setMemberSeats] = useState<Seat[]>([])
	const [constants, setConstants] = useState<SystemConstants>()
	const [workNameTrend, setWorkNameTrend] = useState<WorkNameTrend>(() => ({
		ranking: [],
		ranked_at: Timestamp.now(),
	}))
	const [readFailure, setReadFailure] = useState<MonitorFirestoreIssue | null>(
		null,
	)
	const errorHandlerRef = useRef<(error: unknown) => void>(() => undefined)
	const onReadError = useCallback((error: unknown) => {
		errorHandlerRef.current(error)
	}, [])

	useEffect(() => {
		let disposed = false
		let active = false
		let retryAttempt = 0
		let retryTimeoutId: number | undefined
		let unsubscribers: (() => void)[] = []
		const successfulSubscriptions = new Set<string>()

		const stopSubscriptions = () => {
			active = false
			const subscriptionsToStop = unsubscribers
			unsubscribers = []
			for (const unsubscribe of subscriptionsToStop) {
				unsubscribe()
			}
		}

		const markSubscriptionSuccessful = (path: string) => {
			if (!active) {
				return
			}
			successfulSubscriptions.add(path)
			if (
				successfulSubscriptions.size === MONITOR_FIRESTORE_SUBSCRIPTION_COUNT
			) {
				retryAttempt = 0
				setReadFailure(null)
			}
		}

		const handleReadError = (error: unknown) => {
			if (!active || disposed) {
				return
			}
			const issue = classifyMonitorFirestoreError(error)
			stopSubscriptions()
			setReadFailure(issue)
			if (!shouldRetryMonitorFirestoreRead(error)) {
				return
			}

			const retryDelay = getMonitorFirestoreRetryDelay(retryAttempt)
			retryAttempt += 1
			retryTimeoutId = window.setTimeout(() => {
				retryTimeoutId = undefined
				subscribe()
			}, retryDelay)
		}

		function subscribe(): void {
			if (disposed) {
				return
			}
			successfulSubscriptions.clear()
			active = true

			try {
				const db = getFirestore(getFirebaseApp())
				const menuQuery = query(
					collection(db, 'menu'),
					orderBy('code', 'asc'),
				).withConverter(firestoreMenuConverter)
				unsubscribers.push(
					onSnapshot(
						menuQuery,
						(snapshot) => {
							try {
								setMenuItems(snapshot.docs.map((menuDoc) => menuDoc.data()))
								markSubscriptionSuccessful('menu')
							} catch (error) {
								handleReadError(error)
							}
						},
						handleReadError,
					),
				)

				const generalSeatsQuery = query(collection(db, 'seats')).withConverter(
					firestoreSeatConverter,
				)
				unsubscribers.push(
					onSnapshot(
						generalSeatsQuery,
						(snapshot) =>
							handleSeatsSnapshot(
								snapshot,
								(seats) => {
									setGeneralSeats(seats)
									markSubscriptionSuccessful('seats')
								},
								handleReadError,
							),
						handleReadError,
					),
				)

				const memberSeatsQuery = query(
					collection(db, 'member-seats'),
				).withConverter(firestoreSeatConverter)
				unsubscribers.push(
					onSnapshot(
						memberSeatsQuery,
						(snapshot) =>
							handleSeatsSnapshot(
								snapshot,
								(seats) => {
									setMemberSeats(seats)
									markSubscriptionSuccessful('member-seats')
								},
								handleReadError,
							),
						handleReadError,
					),
				)

				const workNameTrendQuery = query(
					collection(db, 'work-name-trend'),
				).withConverter(firestoreWorkNameTrendConverter)
				unsubscribers.push(
					onSnapshot(
						workNameTrendQuery,
						(snapshot) => {
							handleWorkNameTrendSnapshot(
								snapshot,
								setWorkNameTrend,
								handleReadError,
							)
							markSubscriptionSuccessful('work-name-trend')
						},
						handleReadError,
					),
				)

				unsubscribers.push(
					onSnapshot(
						doc(db, 'config', 'constants').withConverter(
							firestoreConstantsConverter,
						),
						(snapshot) =>
							handleConstantsSnapshot(
								snapshot,
								(nextConstants) => {
									setConstants(nextConstants)
									markSubscriptionSuccessful('config/constants')
								},
								handleReadError,
							),
						handleReadError,
					),
				)
			} catch (error) {
				handleReadError(error)
			}
		}

		errorHandlerRef.current = handleReadError
		subscribe()

		return () => {
			disposed = true
			errorHandlerRef.current = () => undefined
			if (retryTimeoutId !== undefined) {
				window.clearTimeout(retryTimeoutId)
			}
			stopSubscriptions()
		}
	}, [])

	return {
		menuItems,
		generalSeats,
		memberSeats,
		constants,
		workNameTrend,
		readFailure,
		onReadError,
	}
}
