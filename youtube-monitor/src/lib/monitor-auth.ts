import {
	browserLocalPersistence,
	getAuth,
	onIdTokenChanged,
	setPersistence,
	signInWithEmailAndPassword,
	signOut,
	type User,
} from 'firebase/auth'
import { FirebaseConfigurationError } from './firebase-config'
import { getFirebaseApp } from './firestore'
import {
	checkMonitorFirestoreAccess,
	type MonitorFirestoreIssue,
} from './monitor-firestore-access'

export type MonitorAuthorizationState =
	| { status: 'checking' }
	| { status: 'signed-out' }
	| { status: 'denied'; issue: MonitorFirestoreIssue }
	| { status: 'authorized'; user: User }
	| { status: 'error' }
	| { status: 'configuration-error' }

/** 一時的な障害で読み取りの可否を確かめられなかったときに、確かめ直す間隔。失敗のたびに2倍に延ばす。 */
export const MONITOR_ACCESS_RETRY_BASE_DELAY_MS = 1_000
export const MONITOR_ACCESS_RETRY_MAX_DELAY_MS = 30_000

type AuthorizationObserver = (state: MonitorAuthorizationState) => void

const getMonitorAuth = () => getAuth(getFirebaseApp())

export const observeMonitorAuthorization = (
	observer: AuthorizationObserver,
): (() => void) => {
	let stopped = false
	let tokenRevision = 0
	let authorizedUid: string | null = null
	let unsubscribe: () => void = () => undefined
	let retryTimeoutId: number | undefined

	/**
	 * 読み取りの可否を確かめて通知する。一時的な障害なら、次のトークンの更新（約1時間後）を
	 * 待たずに確かめ直し、許可済みの画面はその間も閉じない。認証切れ・拒否・設定なし・
	 * 想定外の例外では閉じる。
	 */
	const checkAccess = async (
		user: User,
		revision: number,
		retryAttempt = 0,
	): Promise<void> => {
		const access = await checkMonitorFirestoreAccess()
		if (stopped || revision !== tokenRevision) {
			return
		}
		if (access === 'ready') {
			authorizedUid = user.uid
			observer({ status: 'authorized', user })
			return
		}
		if (access !== 'unreachable') {
			authorizedUid = null
			observer({ status: 'denied', issue: access })
			return
		}
		if (authorizedUid !== user.uid) {
			observer({ status: 'denied', issue: 'firestore-error' })
		}
		retryTimeoutId = window.setTimeout(
			() => void checkAccess(user, revision, retryAttempt + 1),
			Math.min(
				MONITOR_ACCESS_RETRY_BASE_DELAY_MS * 2 ** retryAttempt,
				MONITOR_ACCESS_RETRY_MAX_DELAY_MS,
			),
		)
	}

	void Promise.resolve()
		.then(async () => {
			if (stopped) {
				return
			}
			const auth = getMonitorAuth()
			await setPersistence(auth, browserLocalPersistence)
			if (stopped) {
				return
			}

			unsubscribe = onIdTokenChanged(
				auth,
				(user) => {
					if (stopped) {
						return
					}
					const revision = ++tokenRevision
					window.clearTimeout(retryTimeoutId)
					if (user === null) {
						authorizedUid = null
						observer({ status: 'signed-out' })
						return
					}

					if (authorizedUid !== user.uid) {
						observer({ status: 'checking' })
					}
					void checkAccess(user, revision)
				},
				() => {
					if (!stopped) {
						tokenRevision++
						window.clearTimeout(retryTimeoutId)
						authorizedUid = null
						observer({ status: 'error' })
					}
				},
			)
		})
		.catch((error) => {
			if (!stopped) {
				observer({
					status:
						error instanceof FirebaseConfigurationError
							? 'configuration-error'
							: 'error',
				})
			}
		})

	return () => {
		stopped = true
		tokenRevision++
		window.clearTimeout(retryTimeoutId)
		unsubscribe()
	}
}

export const signInMonitor = async (
	email: string,
	password: string,
): Promise<void> => {
	const auth = getMonitorAuth()
	await setPersistence(auth, browserLocalPersistence)
	await signInWithEmailAndPassword(auth, email, password)
}

export const signOutMonitor = async (): Promise<void> => {
	await signOut(getMonitorAuth())
}
