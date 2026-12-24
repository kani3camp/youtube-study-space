import { initializeApp } from 'firebase/app'
import {
	getToken,
	initializeAppCheck,
	ReCaptchaEnterpriseProvider,
} from 'firebase/app-check'
import {
	browserLocalPersistence,
	initializeAuth,
	onAuthStateChanged,
	signInWithCustomToken,
	signOut,
} from 'firebase/auth'
import { RequestError } from './features/mypage/memory'
import { createMonthFeature } from './features/mypage/month/feature'
import { sessionToken } from './lib/auth-error'
import { POLICY_VERSIONS } from './public-policy-config'
import { BrowserRuntime, type BrowserSession } from './runtime'

// 公開Firebase設定だけを置く。管理者認証情報・OAuthクライアントシークレット・
// デバッグトークン・ユーザーメタデータ・MyPageレスポンスをVite設定に含めない。
export function initializeRuntime() {
	const env = import.meta.env
	// 同意する本文の版はソースの定数で固定し、ビルド設定では変えない。
	const policy = { ...POLICY_VERSIONS }
	const config = {
		apiKey: env.VITE_FIREBASE_API_KEY,
		authDomain: env.VITE_FIREBASE_AUTH_DOMAIN,
		projectId: env.VITE_FIREBASE_PROJECT_ID,
		appId: env.VITE_FIREBASE_APP_ID,
	}
	if (!Object.values(config).every(Boolean) || !env.VITE_APP_CHECK_SITE_KEY)
		return new BrowserRuntime(null, policy, fetch, 'LOGIN_UNAVAILABLE')
	try {
		const app = initializeApp(config)
		const auth = initializeAuth(app, { persistence: browserLocalPersistence })
		const appCheck = initializeAppCheck(app, {
			provider: new ReCaptchaEnterpriseProvider(env.VITE_APP_CHECK_SITE_KEY),
			isTokenAutoRefreshEnabled: true,
		})
		const session: BrowserSession = {
			currentUID: () => auth.currentUser?.uid ?? null,
			idToken: async (uid, force) => {
				if (!auth.currentUser || auth.currentUser.uid !== uid)
					throw new RequestError(401, 'AUTH_REQUIRED')
				const user = auth.currentUser
				return sessionToken(() => user.getIdToken(force))
			},
			appCheck: async (force) => {
				try {
					return (await getToken(appCheck, force)).token
				} catch {
					throw new RequestError(403, 'APP_CHECK_REQUIRED')
				}
			},
			subscribe: (listener) =>
				onAuthStateChanged(
					auth,
					(user) => listener(user?.uid ?? null),
					() => listener(null),
				),
			recheck: async () => {
				await auth.authStateReady()
				return auth.currentUser?.uid ?? null
			},
			signIn: async (token) =>
				(await signInWithCustomToken(auth, token)).user.uid,
			signOut: () => signOut(auth),
		}
		return new BrowserRuntime(
			session,
			policy,
			fetch,
			null,
			// ビルド時に値へ置き換わる形で直接書き、無効なら月の記録のコードを丸ごと落とす。
			import.meta.env.VITE_MYPAGE_MONTHLY_HISTORY === 'true'
				? createMonthFeature
				: null,
		)
	} catch {
		return new BrowserRuntime(null, policy, fetch, 'SUPPORTED_BROWSER_REQUIRED')
	}
}
