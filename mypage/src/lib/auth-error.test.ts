import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest'
import fixture from '../../../docs/mypage/fixtures/available.json'
import { createLoader } from '../features/mypage/client'
import { MyPageMemory } from '../features/mypage/memory'
import { sessionToken } from './auth-error'

const failure = (code: string) =>
	Object.assign(new Error('synthetic'), { code })

// 実物のSDKにサーバーの応答を与え、SDKが作るコードと、このアプリの扱いの対応を固定する。
// SDKは読み込み時のfetchを使い続けるため、1回だけ差し替え、応答は変数で切り替える。
let tokenFailure = { status: 400, message: '' }
const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
	const url = String(input)
	if (url.includes('signInWithCustomToken'))
		return Response.json({
			idToken: 'synthetic-id',
			refreshToken: 'synthetic-refresh',
			expiresIn: '3600',
		})
	if (url.includes('accounts:lookup'))
		return Response.json({ users: [{ localId: 'synthetic' }] })
	if (url.includes('/v1/token'))
		return Response.json(
			{ error: { message: tokenFailure.message } },
			{ status: tokenFailure.status },
		)
	throw new Error(`unexpected request: ${url}`)
})
beforeAll(() => vi.stubGlobal('fetch', fetchMock))
afterAll(() => vi.unstubAllGlobals())

async function refreshWithServerError(status: number, message: string) {
	tokenFailure = { status, message }
	const { deleteApp, initializeApp } = await import('firebase/app')
	const { inMemoryPersistence, initializeAuth, signInWithCustomToken } =
		await import('firebase/auth')
	const app = initializeApp({ apiKey: 'synthetic' }, `synthetic-${message}`)
	try {
		const auth = initializeAuth(app, { persistence: inMemoryPersistence })
		const { user } = await signInWithCustomToken(auth, 'synthetic-custom')
		let sdkCode: unknown
		const error = await sessionToken(async () => {
			try {
				return await user.getIdToken(true)
			} catch (cause) {
				sdkCode = (cause as { code?: unknown }).code
				throw cause
			}
		}).then(
			() => null,
			(cause: unknown) => cause,
		)
		return { sdkCode, error }
	} finally {
		await deleteApp(app)
	}
}

describe('sessionToken', () => {
	it.each([
		['USER_NOT_FOUND', 'auth/user-token-expired'],
		['TOKEN_EXPIRED', 'auth/user-token-expired'],
		['USER_DISABLED', 'auth/user-disabled'],
		['INVALID_REFRESH_TOKEN', 'auth/invalid-refresh-token'],
	])(
		'SDKのトークン更新が %s（%s）で失敗したら、失効として扱う',
		async (message, sdkCode) => {
			const result = await refreshWithServerError(400, message)
			expect(result.sdkCode).toBe(sdkCode)
			expect(result.error).toMatchObject({
				status: 401,
				code: 'AUTH_REQUIRED',
			})
		},
	)

	it.each([
		['Internal error encountered.', 'auth/internal-error-encountered.'],
		[
			'The service is currently unavailable.',
			'auth/the-service-is-currently-unavailable.',
		],
	])(
		'Firebaseの5xx「%s」は %s になるが、失効として扱わない',
		async (message, sdkCode) => {
			const result = await refreshWithServerError(503, message)
			expect(result.sdkCode).toBe(sdkCode)
			expect(result.error).toMatchObject({ code: sdkCode })
		},
	)

	it('表示中の更新で利用者の削除が分かったら、個人データを消してログアウトする', async () => {
		let ended = false
		const signOut = vi.fn(async () => {})
		const memory = new MyPageMemory(
			createLoader(
				{
					currentUID: () => 'synthetic',
					idToken: () =>
						sessionToken(async () => {
							if (ended) throw failure('auth/user-not-found')
							return 'synthetic-id'
						}),
					appCheck: async () => 'synthetic-app',
				},
				async () => Response.json(fixture),
			),
			signOut,
		)
		memory.setIdentity('synthetic')
		await vi.waitFor(() => expect(memory.getSnapshot().data).not.toBeNull())
		ended = true
		await memory.refresh(true)
		expect(signOut).toHaveBeenCalledOnce()
		expect(memory.getSnapshot()).toMatchObject({
			phase: 'anonymous',
			data: null,
			error: 'AUTH_REQUIRED',
		})
		memory.dispose()
	})
})
