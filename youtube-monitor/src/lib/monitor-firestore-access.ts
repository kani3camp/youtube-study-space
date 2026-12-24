import { doc, getDocFromServer, getFirestore } from 'firebase/firestore'
import { getFirebaseApp } from './firestore'
import { MonitorConfigMissingError } from './monitor-access-issues'

export type MonitorFirestoreIssue =
	'firestore-denied' | 'firestore-config-missing' | 'firestore-error'

/** 'unreachable' は、一時的な障害で可否を確かめられなかったことを表す。 */
export type MonitorFirestoreAccess =
	'ready' | 'unreachable' | MonitorFirestoreIssue

const TRANSIENT_FIRESTORE_CODES = new Set([
	'aborted',
	'deadline-exceeded',
	'internal',
	'resource-exhausted',
	'unavailable',
	'unknown',
])

/** 待てば直る見込みのある障害か。認証切れ・権限・設定・想定外の例外は含めない。 */
export const isTransientFirestoreError = (error: unknown): boolean =>
	typeof error === 'object' &&
	error !== null &&
	'code' in error &&
	typeof error.code === 'string' &&
	TRANSIENT_FIRESTORE_CODES.has(error.code)

export const classifyMonitorFirestoreError = (
	error: unknown,
): MonitorFirestoreIssue => {
	if (error instanceof MonitorConfigMissingError) {
		return 'firestore-config-missing'
	}
	return typeof error === 'object' &&
		error !== null &&
		'code' in error &&
		error.code === 'permission-denied'
		? 'firestore-denied'
		: 'firestore-error'
}

export async function checkMonitorFirestoreAccess(): Promise<MonitorFirestoreAccess> {
	try {
		// 許可リストを直接読まず、実際のRulesが許可する既存文書で確認する。
		// キャッシュだけで成功と判断せず、文書の内容も診断には使わない。
		const snapshot = await getDocFromServer(
			doc(getFirestore(getFirebaseApp()), 'config', 'constants'),
		)
		return snapshot.exists() ? 'ready' : 'firestore-config-missing'
	} catch (error) {
		return isTransientFirestoreError(error)
			? 'unreachable'
			: classifyMonitorFirestoreError(error)
	}
}
