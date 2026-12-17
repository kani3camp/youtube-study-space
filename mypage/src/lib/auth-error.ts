const endedSessionCodes = new Set([
	'auth/user-token-expired',
	'auth/user-disabled',
	'auth/invalid-user-token',
	'auth/invalid-refresh-token',
])

// Firebase がログインの失効を明示したエラーだけを選ぶ。通信の失敗などの一時的なエラーは含めない。
export function isEndedSessionError(error: unknown) {
	return (
		error instanceof Error &&
		'code' in error &&
		typeof error.code === 'string' &&
		endedSessionCodes.has(error.code)
	)
}
