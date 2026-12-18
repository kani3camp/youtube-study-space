import { RequestError } from '../features/mypage/memory'

// SDKがログインの失効・利用者の削除や無効化を明示するコード。トークン更新では、サーバーの
// USER_NOT_FOUNDもTOKEN_EXPIREDも auth/user-token-expired になる。
// NOTE: 「知らない auth/* は失効」とは扱わない。SDKはサーバーの5xxの文をそのままコードに
// 変換する（例: auth/internal-error-encountered.）ため、Firebaseの一時障害でログアウトしてしまう。
const endedSessionCodes = new Set([
	'auth/user-token-expired',
	'auth/user-disabled',
	'auth/user-not-found',
	'auth/invalid-user-token',
	'auth/invalid-refresh-token',
])

function isEndedSession(error: unknown) {
	return (
		error instanceof Error &&
		'code' in error &&
		typeof error.code === 'string' &&
		endedSessionCodes.has(error.code)
	)
}

// IDトークンの取得で分かったログインの失効を、一時的な失敗と区別して401として返す。
export async function sessionToken(getIdToken: () => Promise<string>) {
	try {
		return await getIdToken()
	} catch (error) {
		if (isEndedSession(error)) throw new RequestError(401, 'AUTH_REQUIRED')
		throw error
	}
}
