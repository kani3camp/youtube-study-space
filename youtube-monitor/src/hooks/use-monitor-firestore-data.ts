import {
	collection,
	type DocumentSnapshot,
	doc,
	getFirestore,
	onSnapshot,
	orderBy,
	type QuerySnapshot,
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
	isSameSystemConstants,
	type SystemConstants,
} from '../lib/firestore'
import {
	classifyMonitorFirestoreError,
	type MonitorFirestoreIssue,
} from '../lib/monitor-firestore-access'
import {
	createSeatsSnapshotHandler,
	handleConstantsSnapshot,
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

// データが同じままサーバーと同期したことも受け取る。
const SNAPSHOT_LISTEN_OPTIONS = { includeMetadataChanges: true }

const hasDocumentChanges = (snapshot: {
	docChanges: () => readonly unknown[]
}): boolean => snapshot.docChanges().length > 0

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
 * 一時障害では全購読を止めて指数バックオフで張り直し、全購読でサーバーからの
 * 正常な応答を確認してからエラー表示を解除する。キャッシュだけで復帰すると、
 * 古い設定や在席状況で席数を制御してしまう。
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
		// 読み取り障害の発生から、全購読のサーバー応答を確認するまでの間 true。
		let recovering = false
		const serverConfirmedPaths = new Set<string>()

		const stopSubscriptions = () => {
			active = false
			const subscriptionsToStop = unsubscribers
			unsubscribers = []
			for (const unsubscribe of subscriptionsToStop) {
				unsubscribe()
			}
		}

		const markServerConfirmed = (path: string) => {
			serverConfirmedPaths.add(path)
			if (
				recovering &&
				serverConfirmedPaths.size === MONITOR_FIRESTORE_SUBSCRIPTION_COUNT
			) {
				recovering = false
				retryAttempt = 0
				setReadFailure(null)
			}
		}

		/**
		 * サーバー応答の確認と、データの反映を分けて扱う。
		 * メタデータだけの更新では反映を省き、再描画や席数の見直しを起こさない。
		 */
		const createSnapshotListener = <
			Snapshot extends { metadata: { fromCache: boolean } },
		>(
			path: string,
			hasDataChanges: (snapshot: Snapshot) => boolean,
			apply: (snapshot: Snapshot) => void,
		) => {
			let applied = false
			return (snapshot: Snapshot) => {
				if (!active) {
					return
				}
				const { fromCache } = snapshot.metadata
				if (recovering && fromCache && !serverConfirmedPaths.has(path)) {
					return
				}
				if (!applied || hasDataChanges(snapshot)) {
					applied = true
					apply(snapshot)
				}
				// apply が読み取りエラーを通知した場合は、購読がすでに止まっている。
				if (active && !fromCache) {
					markServerConfirmed(path)
				}
			}
		}

		// 購読を張り直しても、読めない外見を知らせ直さないよう、購読の外で作る。
		const handleGeneralSeats = createSeatsSnapshotHandler('seats')
		const handleMemberSeats = createSeatsSnapshotHandler('member-seats')

		// 席数 API は同じ文書の desired-* を書き換える。制御に使う値が同じ間は
		// 参照を保ち、API 自身の書き込みで席数の見直しが繰り返されるのを防ぐ。
		let appliedConstants: SystemConstants | undefined
		const applyConstants = (next: SystemConstants) => {
			if (appliedConstants && isSameSystemConstants(appliedConstants, next)) {
				return
			}
			appliedConstants = next
			setConstants(next)
		}

		const handleReadError = (error: unknown) => {
			if (!active || disposed) {
				return
			}
			const issue = classifyMonitorFirestoreError(error)
			stopSubscriptions()
			recovering = true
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
			serverConfirmedPaths.clear()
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
						SNAPSHOT_LISTEN_OPTIONS,
						createSnapshotListener<QuerySnapshot<Menu>>(
							'menu',
							hasDocumentChanges,
							(snapshot) => {
								try {
									setMenuItems(snapshot.docs.map((menuDoc) => menuDoc.data()))
								} catch (error) {
									handleReadError(error)
								}
							},
						),
						handleReadError,
					),
				)

				const generalSeatsQuery = query(collection(db, 'seats')).withConverter(
					firestoreSeatConverter,
				)
				unsubscribers.push(
					onSnapshot(
						generalSeatsQuery,
						SNAPSHOT_LISTEN_OPTIONS,
						createSnapshotListener<QuerySnapshot<Seat>>(
							'seats',
							hasDocumentChanges,
							(snapshot) =>
								handleGeneralSeats(snapshot, setGeneralSeats, handleReadError),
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
						SNAPSHOT_LISTEN_OPTIONS,
						createSnapshotListener<QuerySnapshot<Seat>>(
							'member-seats',
							hasDocumentChanges,
							(snapshot) =>
								handleMemberSeats(snapshot, setMemberSeats, handleReadError),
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
						SNAPSHOT_LISTEN_OPTIONS,
						createSnapshotListener<QuerySnapshot<WorkNameTrend>>(
							'work-name-trend',
							hasDocumentChanges,
							(snapshot) =>
								handleWorkNameTrendSnapshot(
									snapshot,
									setWorkNameTrend,
									handleReadError,
								),
						),
						handleReadError,
					),
				)

				unsubscribers.push(
					onSnapshot(
						doc(db, 'config', 'constants').withConverter(
							firestoreConstantsConverter,
						),
						SNAPSHOT_LISTEN_OPTIONS,
						createSnapshotListener<DocumentSnapshot<SystemConstants>>(
							'config/constants',
							// 文書の購読には変更差分がないため、反映時に値を比べる。
							() => true,
							(snapshot) =>
								handleConstantsSnapshot(
									snapshot,
									applyConstants,
									handleReadError,
								),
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
