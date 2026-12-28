import {
	createRootRoute,
	createRoute,
	createRouter,
	Link,
	Navigate,
	Outlet,
	type RouterHistory,
	redirect,
	useRouterState,
} from '@tanstack/react-router'
import {
	createContext,
	useContext,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
	useSyncExternalStore,
} from 'react'
import { AccountAvatar } from './components/avatar'
import { ExternalLink } from './components/links'
import { PublicFooter } from './components/public-footer'
import {
	POLICY_PAGES_SHOW_MYPAGE_ENTRY,
	SiteHeader,
} from './components/site-header'
import { ContactPage } from './contact'
import { ResponseError, ResponseTimeoutError } from './features/mypage/client'
import {
	isTemporaryFailure,
	LINK_REMOVED,
	RequestError,
	type RestrictionCode,
	restrictionFrom,
	SESSION_UNCONFIRMED,
} from './features/mypage/memory'
import { MonthCards } from './features/mypage/month/view'
import { MyPageView } from './features/mypage/view'
import { PublicHome } from './home'
import { isOpaqueReference } from './lib/opaque-reference'
import { maintenanceDestination } from './maintenance'
import { maintenanceAnnouncementURLForProject } from './maintenance-announcement'
import { PrivacyPolicy, TermsOfUse } from './policies'
import { consentKey, createPrivacy } from './privacy'
import { focusRouteStart } from './route-focus'
import type { BrowserRuntime, ChannelConfirmation } from './runtime'
import { UnlinkSection } from './unlink'
import { liveURLForProject } from './youtube-channel'

type LoginSearch = {
	error?: string
	logout?: boolean
	supportChallenge?: string
	supportInvalid?: boolean
}
type ContactSearch = { supportError?: boolean }
// APIのコールバックが /login?error= に付けるコードごとの、短い理由と次の操作。
const loginErrorMessages = new Map([
	[
		'oauth_denied',
		'Googleでの確認がキャンセルされました。ログインするには、もう一度お試しください。',
	],
	[
		'oauth_scope_insufficient',
		'YouTubeチャンネルを確認する許可がオフになっていました。もう一度やり直し、Googleの画面で許可してください。',
	],
	[
		'channel_unavailable',
		'選んだGoogleアカウントでYouTubeチャンネルを確認できませんでした。配信のチャットで使っているアカウントを選び直してください。',
	],
	[
		'channel_ambiguous',
		'YouTubeチャンネルを1つに特定できませんでした。別のアカウントかチャンネルを選び直してください。',
	],
	[
		'oauth_transaction_expired',
		'手続きの有効期限が切れました。もう一度最初からやり直してください。',
	],
	[
		'oauth_state_invalid',
		// Cookieを保存できないブラウザでも、手続きを照合できずにこのコードになる。
		'手続きの有効期限が切れたか、別の画面でやり直されています。もう一度最初からやり直してください。くり返し表示されるときは、お使いのブラウザ本体の設定でCookieを許可してください。',
	],
])
const supportOAuthErrors = new Set([
	'oauth_failed',
	'oauth_state_invalid',
	'oauth_transaction_expired',
	'oauth_scope_insufficient',
	'channel_unavailable',
	'channel_ambiguous',
	'oauth_denied',
])
const SupportReceipt = createContext<{
	proofRef: string | null
	supportRequestRef: string | null
	set: (proofRef: string | null, supportRequestRef?: string | null) => void
}>({ proofRef: null, supportRequestRef: null, set: () => {} })
const supportPurposeLabel = {
	delete: '保存データの削除依頼',
	revoke: 'すべてのログインの解除依頼',
	disclosure: '保存データの開示依頼',
}
const supportGuidance =
	'ご自身で依頼し、運営からの返信でこのリンクを受け取った場合だけ進んでください。心当たりがなければ、この画面を閉じてください。'
const CookieSettings = createContext<() => void>(() => {})

// Googleの画面への移動を待つ時間（ミリ秒）。
const leaveTimeout = 10_000

const supportRestart =
	'届いた本人確認リンクをもう一度開いてください。開けない場合は、お問い合わせからご連絡ください。'

// 依頼の本人確認では、通常のログインをやり直しても手続きが進まないため、依頼側のやり直し方を示す。
// confirmは結果が分からない失敗でも送り直さず、リンクから新しく確認する。
function supportMessage(error: unknown) {
	const code = error instanceof RequestError ? error.code : ''
	if (code === 'OAUTH_TRANSACTION_EXPIRED')
		return `本人確認の有効期限が切れました。${supportRestart}`
	if (code.startsWith('OAUTH_TRANSACTION_'))
		return `本人確認の有効期限が切れたか、別の画面でやり直されています。${supportRestart}`
	if (
		code === 'PRIVACY_RECONSENT_REQUIRED' ||
		code === 'POLICY_VERSION_OUTDATED'
	)
		return `プライバシーポリシーまたは利用規約が更新されています。${supportRestart}`
	if (code.startsWith('SUPPORT_')) return message(error)
	if (code === 'RATE_LIMITED')
		return `確認できませんでした。少し待ってから、${supportRestart}`
	return `本人確認を完了できませんでした。${supportRestart}`
}

function message(error: unknown) {
	const code = error instanceof RequestError ? error.code : ''
	if (
		code === 'PRIVACY_RECONSENT_REQUIRED' ||
		code === 'POLICY_VERSION_OUTDATED'
	)
		return '最新のプライバシーポリシーと利用規約を確認し、もう一度ログインしてください。'
	if (code === 'SUPPORT_CHANNEL_MISMATCH')
		return '依頼の対象チャンネルと一致しません。届いた本人確認リンクをもう一度開き、対象のチャンネルを選び直してください。'
	if (code === 'SUPPORT_CHALLENGE_INVALID')
		return '本人確認リンクが無効か、有効期限が切れています。お問い合わせから新しいリンクをご依頼ください。'
	if (code === 'RATE_LIMITED')
		return 'しばらく待ってから、もう一度お試しください。'
	if (code.startsWith('OAUTH_TRANSACTION_'))
		return '確認の有効期限が切れたか、別の画面でやり直されています。ログインからもう一度お試しください。'
	return '手続きを完了できませんでした。少し待ってから、もう一度お試しください。'
}

// 広告ブロックなどの機能がApp Checkの部品や通信を止めると、開始の要求は拒否されるか、応答が届かない。
// サーバーが一時的な障害を返したときは、機能をオフにしても直らないため添えない。
function startMessage(error: unknown) {
	const code = error instanceof RequestError ? error.code : ''
	if (error instanceof ResponseTimeoutError)
		return '接続に時間がかかり、手続きを始められませんでした。通信状況を確認して、もう一度お試しください。続くときは、広告ブロックなどの機能をオフにするか、別のブラウザでお試しください。'
	if (
		navigator.onLine !== false &&
		(code === 'APP_CHECK_REQUIRED' ||
			(code === 'TEMPORARY_UNAVAILABLE' && !(error instanceof ResponseError)))
	)
		return `${message(error)}続くときは、広告ブロックなどの機能をオフにするか、別のブラウザでお試しください。`
	return message(error)
}

const outdatedPageGuidance =
	'このページを開いた後に、プライバシーポリシーまたは利用規約が更新されました。ページを再読み込みして、新しい内容をご確認ください。'
const updatePendingGuidance =
	'プライバシーポリシーまたは利用規約が更新されました。少し時間をおいてから、ページを開き直してお試しください。'
const outdatedLoginGuidance =
	'ログインの途中で、プライバシーポリシーまたは利用規約が更新されました。新しい内容を確認して、もう一度ログインしてください。'
// 再読み込みのボタンを押したときの、画面の版だけを保存する。
const reloadedPolicyKey = 'oss.reloaded-policy.v1'
// 画面を新しく読み込んで、ログインを始め直すときの行き先。
const freshLoginURL = '/login?logout=true'

// APIだけが先に新しくなった間は、再読み込みしても同じ版の画面が開く。同じ版で再読み込み済みのときと、
// 再読み込みしたことを保存できないときは、案内が繰り返されないよう再読み込みを勧めない。
function canReloadOutdatedPage(version: string) {
	try {
		if (sessionStorage.getItem(reloadedPolicyKey) === version) return false
		sessionStorage.setItem(reloadedPolicyKey, version)
		sessionStorage.removeItem(reloadedPolicyKey)
		return true
	} catch {
		return false
	}
}

function isPolicyOutdated(error: unknown) {
	return (
		error instanceof RequestError &&
		error.status === 409 &&
		error.code === 'POLICY_VERSION_OUTDATED'
	)
}

function forgetReloadedPolicy() {
	try {
		sessionStorage.removeItem(reloadedPolicyKey)
	} catch {
		/* 保存できない環境では、消す記録もない。 */
	}
}

// NOTE: createApp は runtime / history / privacyServices を閉包で共有するアプリ生成ファクトリで、
// 内部のコンポーネントとフックはその閉包に依存する。1 回の呼び出しで 1 つのアプリを構築し、
// 各コンポーネントの同一性はその中で安定するため、biome.json で noComponentHookFactories を
// このファイルに限り無効化している。
export function createApp(
	runtime: BrowserRuntime,
	history?: RouterHistory,
	privacyServices = createPrivacy(),
	maintenanceAnnouncementURL = maintenanceAnnouncementURLForProject(
		import.meta.env.VITE_FIREBASE_PROJECT_ID,
	),
	liveURL = liveURLForProject(import.meta.env.VITE_FIREBASE_PROJECT_ID),
) {
	function useMemory() {
		return useSyncExternalStore(
			runtime.memory.subscribe,
			runtime.memory.getSnapshot,
		)
	}
	function useMaintenance() {
		return useSyncExternalStore(
			runtime.maintenance.subscribe,
			runtime.maintenance.getSnapshot,
		)
	}
	const policyVersion = `${runtime.policy.privacy}:${runtime.policy.terms}`
	// 画面の版が古いと、この画面で同意し直しても必ず断られる。
	function outdatedPageMessage() {
		return canReloadOutdatedPage(policyVersion)
			? outdatedPageGuidance
			: updatePendingGuidance
	}
	function ReloadOutdatedPage() {
		return (
			<button
				className="button primary full-width"
				type="button"
				onClick={() => {
					try {
						sessionStorage.setItem(reloadedPolicyKey, policyVersion)
					} catch {
						/* 案内を出した後に保存できなくなっても、押した操作は行う。 */
					}
					location.replace(freshLoginURL)
				}}
			>
				ページを再読み込み
			</button>
		)
	}
	function MaintenanceGatePending() {
		const maintenance = useMaintenance()
		const unknown = maintenance.phase === 'unknown'
		return (
			<main className="main-content public-page maintenance-page">
				<section className="card maintenance-card" aria-live="polite">
					<p className="eyebrow">マイページ</p>
					<h1>
						{unknown
							? '現在、マイページの状態を確認できません'
							: 'マイページの状態を確認しています'}
					</h1>
					<p>
						{unknown
							? '通信状況を確認して、もう一度お試しください。'
							: '確認が終わるまで、この画面でお待ちください。'}
					</p>
					{unknown && (
						<button
							className="button primary"
							type="button"
							onClick={() => window.location.reload()}
						>
							再読み込み
						</button>
					)}
				</section>
			</main>
		)
	}
	function RestrictionNotice({ code }: { code: RestrictionCode }) {
		const state = useMemory()
		return (
			<section
				className="card login-card"
				aria-labelledby="restriction-heading"
			>
				<h1 id="restriction-heading">
					{code === 'DATA_DELETION_IN_PROGRESS'
						? '保存データの削除手続き中です'
						: 'サービスの利用を制限しています'}
				</h1>
				<p role="alert">
					{code === 'DATA_DELETION_IN_PROGRESS'
						? '削除手続きが進行しているため、マイページの利用や連携の解除はできません。手続きについては、お問い合わせからご連絡ください。'
						: 'このチャンネルでは、マイページの利用や連携の解除はできません。利用制限や連携の解除については、お問い合わせからご連絡ください。'}
				</p>
				<div className="hero-links">
					<Link className="button" to="/">
						トップへ戻る
					</Link>
					<Link className="button" to="/contact">
						お問い合わせ
					</Link>
					<Link className="button" to="/login" search={{ logout: true }}>
						別のチャンネルでログイン
					</Link>
					{runtime.session?.currentUID() && (
						<button
							className="button"
							type="button"
							onClick={() => void runtime.memory.logout()}
						>
							{state.error === 'LOGOUT_FAILED'
								? 'ログアウトを再試行'
								: 'ログアウト'}
						</button>
					)}
				</div>
			</section>
		)
	}
	// 保存済みのログインを一時的に確認できないときの案内。個人データは出さない。
	function SessionUnconfirmed() {
		const state = useMemory()
		const [note, setNote] = useState('')
		const wasBusy = useRef(false)
		useEffect(() => {
			if (wasBusy.current && !state.busy) setNote('まだ確認できませんでした。')
			wasBusy.current = state.busy
		}, [state.busy])
		return (
			<main className="main-content public-page">
				<section
					className="card login-card"
					aria-labelledby="session-unconfirmed-heading"
				>
					<h1 id="session-unconfirmed-heading">
						ログイン状態を確認できませんでした
					</h1>
					<p role="alert">
						ログインは解除されていません。通信状況を確認するか、少し待ってからもう一度お試しください。
					</p>
					<div className="hero-links">
						<button
							className="button primary"
							type="button"
							// disabledにするとフォーカスが外れる。確認中の二重送信はruntimeが防ぐ。
							aria-disabled={state.busy}
							onClick={() => {
								if (!runtime.retrySession())
									setNote(
										'まだ確認できません。少し待ってから、もう一度お試しください。',
									)
							}}
						>
							再試行
						</button>
						<button
							className="button"
							type="button"
							onClick={() => void runtime.memory.logout()}
						>
							ログアウト
						</button>
					</div>
					{/* 押した結果を必ず画面と読み上げで伝える。文が変わるたびに読まれるよう、要素は残す。 */}
					<p role="status">{state.busy ? '確認しています…' : note}</p>
				</section>
			</main>
		)
	}
	function Root() {
		const [cookieOpen, setCookieOpen] = useState(false)
		const [receipt, setReceipt] = useState<{
			proofRef: string
			supportRequestRef: string | null
		} | null>(null)
		const cookieDialog = useRef<HTMLDialogElement>(null)
		const cookieOpener = useRef<HTMLElement | null>(null)
		const runtimeDisposer = useRef<(() => void) | null>(null)
		const consent = useSyncExternalStore(
			privacyServices.consent.subscribe,
			privacyServices.consent.getSnapshot,
		)
		const auth = useMemory()
		const maintenance = useMaintenance()
		const href = useRouterState({ select: (state) => state.location.href })
		const openCookie = () => {
			cookieOpener.current =
				document.activeElement instanceof HTMLElement
					? document.activeElement
					: null
			setCookieOpen(true)
		}
		// ルーターは大文字小文字や末尾の / の違いを区別せずにページを選ぶため、
		// 画面ごとの判定は、ルーターが選んだルートのパスで行う。
		// どのルートにも当たらない URL は、そろえずにそのまま扱う。
		const pathname = useRouterState({
			select: ({ location }): string => {
				const [, params, route] = router.getMatchedRoutes(location.pathname)
				// 途中までしか当たらないときは、残りが ** に入る。
				return route && params['**'] === undefined
					? route.fullPath
					: location.pathname
			},
		})
		useLayoutEffect(() => {
			let stopRouteFocus = () => {}
			// 移動が始まった時点で前の画面の見張りを止める。移動先がハッシュ付きでも、
			// 描画で前の画面の見張りが働いて移動先のフォーカスを奪うことがない。
			const unsubscribeBefore = router.subscribe('onBeforeNavigate', () =>
				stopRouteFocus(),
			)
			const unsubscribe = router.subscribe(
				'onRendered',
				({ fromLocation, pathChanged, toLocation }) => {
					if (pathChanged) stopRouteFocus()
					if (!fromLocation || !pathChanged || toLocation.hash) return
					// フッターを共有するページ遷移でも、描画済みの本文先頭から読み進められるようにする。
					stopRouteFocus = focusRouteStart()
				},
			)
			return () => {
				unsubscribeBefore()
				unsubscribe()
				stopRouteFocus()
			}
		}, [])
		const myPageActive = useRouterState({
			select: (state) =>
				state.matches.some((match) => match.routeId === '/mypage') &&
				!state.matches.some((match) => match._notFound),
		})
		// ルーターが /privacy・/terms のルートに一致させたページ（大文字小文字や末尾の / の違いを含む）。
		const policyPage = useRouterState({
			select: (state) =>
				state.matches.some(
					(match) => match.routeId === '/privacy' || match.routeId === '/terms',
				) && !state.matches.some((match) => match._notFound),
		})
		const publicChrome =
			pathname !== '/mypage' ||
			auth.phase === 'restricted' ||
			auth.error === SESSION_UNCONFIRMED ||
			maintenance.phase !== 'normal'
		const supportLogin =
			pathname === '/login' &&
			new URLSearchParams(href.split('?')[1] ?? '').has('supportChallenge')
		const protectedRoute =
			pathname.startsWith('/mypage') || (pathname === '/login' && !supportLogin)
		const maintenanceRoute = pathname === '/maintenance'
		const channelConfirmRoute = pathname === '/login/channel-confirm'
		// マウントで認証済みUIDを復元する前に、初期ルートを設定する。
		useEffect(() => {
			runtime.memory.setRouteActive(myPageActive)
		}, [myPageActive])
		useLayoutEffect(() => runtime.mountMaintenance(), [])
		useEffect(() => {
			if (
				!runtimeDisposer.current &&
				protectedRoute &&
				maintenance.phase === 'normal'
			)
				runtimeDisposer.current = runtime.mountSession()
		}, [protectedRoute, maintenance.phase])
		useEffect(
			() => () => {
				runtimeDisposer.current?.()
				runtimeDisposer.current = null
			},
			[],
		)
		useLayoutEffect(() => {
			runtime.maintenance.setRouteActive(
				protectedRoute || maintenanceRoute || channelConfirmRoute,
			)
		}, [protectedRoute, maintenanceRoute, channelConfirmRoute])
		useEffect(() => {
			const destination = maintenanceDestination(
				pathname,
				supportLogin,
				maintenance.phase,
			)
			if (destination === '/maintenance') {
				void router.navigate({ to: destination, replace: true })
			}
			if (destination === '/') void router.navigate({ to: '/', replace: true })
		}, [maintenance.phase, pathname, supportLogin])
		useEffect(() => {
			if (maintenance.phase === 'normal') runtime.resumeAfterMaintenance()
		}, [maintenance])
		useEffect(() => privacyServices.analytics.mount(), [])
		useEffect(() => {
			privacyServices.analytics.page(href)
		}, [href])
		useEffect(() => {
			if (pathname === '/mypage' && auth.phase === 'authenticated')
				privacyServices.analytics.event('mypage_viewed')
		}, [pathname, auth.phase])
		useEffect(() => {
			const changed = (event: StorageEvent) => {
				if (event.key === consentKey || event.key === null)
					privacyServices.consent.reload()
			}
			window.addEventListener('storage', changed)
			return () => window.removeEventListener('storage', changed)
		}, [])
		useEffect(() => {
			if (pathname !== '/contact') setReceipt(null)
		}, [pathname])
		useEffect(() => {
			const clear = () => {
				setReceipt(null)
			}
			const clearRestoredPage = (event: PageTransitionEvent) => {
				if (event.persisted) clear()
			}
			let previousUID = runtime.session?.currentUID()
			let identityObserved = false
			const unsubscribe = runtime.session?.subscribe((uid) => {
				if (!identityObserved) {
					identityObserved = true
					previousUID = uid
					return
				}
				if (uid !== previousUID) clear()
				previousUID = uid
			})
			window.addEventListener('pagehide', clear)
			window.addEventListener('pageshow', clearRestoredPage)
			return () => {
				unsubscribe?.()
				window.removeEventListener('pagehide', clear)
				window.removeEventListener('pageshow', clearRestoredPage)
			}
		}, [])
		useEffect(() => {
			if (cookieOpen) cookieDialog.current?.showModal()
		}, [cookieOpen])
		return (
			<SupportReceipt.Provider
				value={{
					proofRef: receipt?.proofRef ?? null,
					supportRequestRef: receipt?.supportRequestRef ?? null,
					set: (proofRef, supportRequestRef = null) =>
						setReceipt(proofRef ? { proofRef, supportRequestRef } : null),
				}}
			>
				<CookieSettings.Provider value={openCookie}>
					<div className={publicChrome ? 'app-shell public-shell' : undefined}>
						{publicChrome && (
							<SiteHeader
								serviceOnly={policyPage && !POLICY_PAGES_SHOW_MYPAGE_ENTRY}
							/>
						)}
						<Outlet />
						{privacyServices.analytics.available &&
							consent.value === 'unset' && (
								<aside
									className="consent-banner"
									aria-labelledby="analytics-consent-heading"
								>
									<h2 id="analytics-consent-heading">
										サイトをもっと使いやすくするために
									</h2>
									<p>
										サイト改善のため、Google
										アナリティクス（GA4）によるアクセス解析にご協力ください。個人を特定する情報は送信せず、設定は後からいつでも変更できます。
									</p>
									<div className="hero-links">
										<button
											className="button"
											type="button"
											onClick={() => privacyServices.consent.set('granted')}
										>
											許可する
										</button>
										<button
											className="button"
											type="button"
											onClick={() => privacyServices.consent.set('denied')}
										>
											許可しない
										</button>
									</div>
								</aside>
							)}
						{publicChrome && <PublicFooter onOpenCookie={openCookie} />}
						{cookieOpen && (
							<dialog
								className="account-dialog"
								ref={cookieDialog}
								onClose={() => {
									setCookieOpen(false)
									queueMicrotask(() => {
										if (cookieOpener.current?.isConnected)
											cookieOpener.current.focus()
										else
											document
												.querySelector<HTMLButtonElement>('.site-footer button')
												?.focus()
									})
								}}
								onKeyDown={(event) => {
									if (event.key !== 'Tab') return
									const targets = [
										...event.currentTarget.querySelectorAll<HTMLElement>(
											'button:not([disabled]), input:not([disabled]), a[href]',
										),
									].filter((item) => item.getClientRects().length > 0)
									const first = targets[0]
									const last = targets.at(-1)
									if (event.shiftKey && document.activeElement === first) {
										event.preventDefault()
										last?.focus()
									} else if (
										!event.shiftKey &&
										document.activeElement === last
									) {
										event.preventDefault()
										first?.focus()
									}
								}}
								aria-labelledby="cookie-heading"
							>
								<h2 id="cookie-heading">Cookie設定</h2>
								{privacyServices.analytics.available ? (
									<>
										<p>
											サイト改善のため、Google
											アナリティクス（GA4）によるアクセス解析にCookieを使用します（個人を特定する情報は送信しません）。
										</p>
										<label className="consent-label">
											<input
												type="checkbox"
												role="switch"
												aria-checked={consent.value === 'granted'}
												checked={consent.value === 'granted'}
												onChange={(event) =>
													privacyServices.consent.set(
														event.target.checked ? 'granted' : 'denied',
													)
												}
											/>
											<span>アクセス解析を許可</span>
										</label>
										{!consent.saved && (
											<p role="alert">
												設定を保存できませんでした。この画面では選択を適用しています。次回はもう一度ご確認ください。
											</p>
										)}
									</>
								) : (
									<p role="status">
										任意のアクセス解析は現在利用していません。利用開始時にあらためてご案内します。
									</p>
								)}
								<p>
									ログイン維持やセキュリティ対策に必要なCookieは常に有効です。
								</p>
								<button
									type="button"
									className="button"
									onClick={() => cookieDialog.current?.close()}
								>
									閉じる
								</button>
							</dialog>
						)}
					</div>
				</CookieSettings.Provider>
			</SupportReceipt.Provider>
		)
	}
	function PublicHomePage() {
		return <PublicHome liveURL={liveURL} />
	}
	// 同意の欄から本文を開いて戻ったときに、付けたチェックを残す。メモリだけに置き、
	// 開いたときと同じ履歴の位置へ戻ったときだけ使う。別に開いたログイン画面へは引き継がず、
	// ログイン画面を一度開いたら消す。
	let keptConsent: {
		entry: string
		privacy: boolean
		terms: boolean
	} | null = null
	function Login() {
		const state = useMemory()
		const maintenance = useMaintenance()
		const search = loginRoute.useSearch()
		const receipt = useContext(SupportReceipt)
		const supportMode = !!search.supportChallenge || !!search.supportInvalid
		const entry = useRouterState({
			select: (state) => state.location.state.__TSR_key,
		})
		const [restored] = useState(() =>
			entry && keptConsent?.entry === entry ? keptConsent : null,
		)
		const [privacy, setPrivacy] = useState(restored?.privacy ?? false)
		const [terms, setTerms] = useState(restored?.terms ?? false)
		// 本文を別タブで開いた後にチェックを変えたときも、古い控えを残さない。
		// biome-ignore lint/correctness/useExhaustiveDependencies: チェックの変更を、控えを消す合図にする
		useEffect(() => {
			keptConsent = null
		}, [privacy, terms])
		const keepConsent = () => {
			if (entry) keptConsent = { entry, privacy, terms }
		}
		const [busy, setBusy] = useState(false)
		const [error, setError] = useState<string | null>(null)
		const [rejectedLink, setRejectedLink] = useState<string | undefined>()
		const controller = useRef<AbortController | null>(null)
		useEffect(() => {
			const interrupt = () => {
				const pending = controller.current
				controller.current = null
				pending?.abort()
				setBusy(false)
				setError(null)
			}
			window.addEventListener('pagehide', interrupt)
			return () => {
				window.removeEventListener('pagehide', interrupt)
				const pending = controller.current
				controller.current = null
				pending?.abort()
			}
		}, [])
		if (!supportMode && maintenance.phase === 'active')
			return <Navigate to="/maintenance" replace />
		if (!supportMode && maintenance.phase !== 'normal')
			return <MaintenanceGatePending />
		if (!supportMode && state.error === SESSION_UNCONFIRMED)
			return <SessionUnconfirmed />
		if (
			!supportMode &&
			(state.phase === 'bootstrapping' || state.phase === 'signing-out')
		)
			return (
				<main className="main-content public-page">
					<p role="status">ログイン状態を確認しています…</p>
				</main>
			)
		if (state.phase === 'authenticated' && !search.logout && !supportMode)
			return <Navigate to="/mypage" replace />
		// 依頼の本人確認では、両文書へのリンクを添えたボタンを押すことが同意になる。
		// 押した時点で、通常のログインと同じく同意の項目と現在の版を送る。
		const consented = supportMode || (privacy && terms)
		const start = async () => {
			if (controller.current || !consented || search.supportInvalid) return
			const current = new AbortController()
			controller.current = current
			setBusy(true)
			setError(null)
			receipt.set(null)
			try {
				if (!supportMode) privacyServices.analytics.event('login_started')
				const url = await runtime.start(current.signal, search.supportChallenge)
				if (controller.current === current && !current.signal.aborted) {
					location.assign(url)
					// Googleの画面が開くまでは、続けて押せないようにする。次の手続きを始めると、先の手続きが無効になる。
					// 画面を離れればpagehideが戻す。移動が取り消されて残った場合に備え、時間でも戻す。
					await new Promise((resolve) => setTimeout(resolve, leaveTimeout))
				}
			} catch (e) {
				if (controller.current === current) {
					// 開始前の一時的な失敗は、この画面のボタンからそのままやり直せる。
					setError(
						supportMode && !isTemporaryFailure(e)
							? supportMessage(e)
							: isPolicyOutdated(e)
								? outdatedPageMessage()
								: startMessage(e),
					)
					if (
						e instanceof RequestError &&
						e.code === 'SUPPORT_CHALLENGE_INVALID'
					)
						setRejectedLink(search.supportChallenge)
				}
			} finally {
				if (controller.current === current) {
					controller.current = null
					setBusy(false)
				}
			}
		}
		// 案内が出ている間は、この画面から始め直しても断られるため、ログインのボタンを押せないようにする。
		const outdated =
			error === outdatedPageGuidance || error === updatePendingGuidance
		return (
			<main className="main-content public-page">
				<section className="card login-card">
					<h1>
						{supportMode ? 'お問い合わせの本人確認' : 'マイページへログイン'}
					</h1>
					<p>
						{supportMode
							? 'ご依頼の本人確認のため、対象のYouTubeチャンネルをGoogleの認証手続きで確認します。確認後に表示される参照番号を、本人確認のリンクが届いたメールに返信していただくと、ご依頼に対応します。'
							: 'YouTubeチャンネルを確認して、自分の作業記録を表示します。Googleアカウントのメールアドレスではなく、確認したYouTubeチャンネルが作業部屋のアカウントになります。'}
					</p>
					{state.phase === 'restricted' && !supportMode && (
						<p className="notice" role="status">
							現在のチャンネルではマイページを利用できません。新しくYouTubeチャンネルを確認してログインできます。
						</p>
					)}
					{/* 依頼の本人確認は既存のセッションを使わないため、ログアウトの失敗で止めない。 */}
					{state.error === 'LOGOUT_FAILED' && !supportMode ? (
						<>
							<p role="alert">
								ログアウトを完了できませんでした。もう一度お試しください。
							</p>
							<button
								className="button"
								type="button"
								onClick={() => void runtime.memory.logout()}
							>
								ログアウトを再試行
							</button>
						</>
					) : (
						<>
							{search.error && (
								<p className="notice" role="alert">
									{loginErrorMessages.get(search.error) ??
										'ログインを完了できませんでした。もう一度お試しください。'}
								</p>
							)}
							{!search.error &&
								!supportMode &&
								state.error === LINK_REMOVED && (
									<p className="notice" role="status">
										連携を解除しました。作業履歴は残っています。もう一度ログインすると、これまでどおり見られます。
									</p>
								)}
							{!search.error &&
								!supportMode &&
								(state.error === 'AUTH_REQUIRED' ||
									state.error === 'WEB_ACCOUNT_REQUIRED') && (
									<p className="notice" role="alert">
										ログインの有効期限が切れたか、ログイン状態が解除されました。もう一度ログインしてください。
									</p>
								)}
							{(state.error === 'PRIVACY_RECONSENT_REQUIRED' ||
								state.error === 'POLICY_VERSION_OUTDATED') && (
								<p role="alert">
									プライバシーポリシーまたは利用規約が更新されています。内容をご確認のうえ、あらためて同意してください。
								</p>
							)}
							{runtime.unavailable && (
								<p role="alert">
									{runtime.unavailable === 'SUPPORTED_BROWSER_REQUIRED'
										? 'このブラウザではログインを開始できません。最新版のChrome、Edge、Firefox、Safariでお試しください。'
										: '現在ログインをご利用いただけません。しばらくしてからお試しください。'}
								</p>
							)}
							{/* 期限切れなどで手続きの用途が分からなくなると、依頼の本人確認からもここへ戻る。 */}
							{!supportMode &&
								(search.error === 'oauth_state_invalid' ||
									search.error === 'oauth_transaction_expired') && (
									<p>
										ご依頼の本人確認の途中だった場合は、届いた本人確認リンクをもう一度開いてください。開けない場合は、
										<Link to="/contact">お問い合わせ</Link>
										からご連絡ください。
									</p>
								)}
							{supportMode && <p className="notice">{supportGuidance}</p>}
							{supportMode && (
								<p role="status">
									この操作は依頼の本人確認です。保存データの削除やログインの解除は、この画面では実行しません。
								</p>
							)}
							{search.supportInvalid && (
								<p role="alert">
									本人確認リンクが無効です。お問い合わせから新しいリンクをご依頼ください。
								</p>
							)}
							{supportMode ? (
								<p>
									<Link to="/privacy">プライバシーポリシー</Link>と
									<Link to="/terms">利用規約</Link>
									をご確認ください。「同意して本人確認を始める」を押すと、両方に同意してGoogleの認証画面へ進みます。
								</p>
							) : (
								<>
									<label className="consent-label">
										<input
											type="checkbox"
											checked={privacy}
											onChange={(e) => setPrivacy(e.target.checked)}
										/>
										<span>
											<Link to="/privacy" onClick={keepConsent}>
												プライバシーポリシー
											</Link>
											を確認し、同意します
										</span>
									</label>
									<label className="consent-label">
										<input
											type="checkbox"
											checked={terms}
											onChange={(e) => setTerms(e.target.checked)}
										/>
										<span>
											<Link to="/terms" onClick={keepConsent}>
												利用規約
											</Link>
											を確認し、同意します
										</span>
									</label>
								</>
							)}
							<button
								className="button primary full-width"
								type="button"
								onClick={() => void start()}
								disabled={
									!consented ||
									busy ||
									outdated ||
									!!runtime.unavailable ||
									!!search.supportInvalid
								}
							>
								{busy
									? '手続きを開始しています…'
									: supportMode
										? '同意して本人確認を始める'
										: 'YouTubeでログイン'}
							</button>
							{supportMode && (
								<p>
									同意しない場合や、Google連携を解除済みなどでこの方法を利用できない場合は、
									<Link to="/contact">お問い合わせ</Link>
									からご連絡ください。個別の確認方法をご案内します。
								</p>
							)}
							{error && <p role="alert">{error}</p>}
							{error === outdatedPageGuidance && <ReloadOutdatedPage />}
							{!runtime.unavailable &&
								!search.supportInvalid &&
								(!search.supportChallenge ||
									search.supportChallenge !== rejectedLink) && (
									<p className="muted">
										{supportMode
											? 'Googleの認証画面へ進めないときは、SafariやChromeなどのブラウザで、届いた本人確認リンクを開き直してください。'
											: 'ログインできないときは、SafariやChromeなどのブラウザで、このページを開き直してください。'}
									</p>
								)}
						</>
					)}
				</section>
			</main>
		)
	}
	function ChannelConfirm() {
		const state = useMemory()
		const maintenance = useMaintenance()
		const [flow, setFlow] = useState<'unknown' | 'login' | 'support'>('unknown')
		const supportFlow = flow === 'support'
		const [retry, setRetry] = useState<'ready' | 'checking' | null>(null)
		const reload = useRef<() => void>(() => {})
		const main = useRef<HTMLElement>(null)
		const retried = useRef(false)
		// 利用者が押した「再試行」が結果の表示で消えたら、見出しから読み進められるようにする。
		// 別の場所へ移ったフォーカスは動かさず、スクロールもしない。
		useLayoutEffect(() => {
			if (retry === 'checking') return
			const heading = main.current?.querySelector('h1')
			if (
				retried.current &&
				retry === null &&
				heading &&
				document.activeElement === document.body
			) {
				heading.tabIndex = -1
				heading.focus({ preventScroll: true })
			}
			retried.current = false
		}, [retry])
		const receipt = useContext(SupportReceipt)
		const [channel, setChannel] = useState<ChannelConfirmation | null>(null)
		const [error, setError] = useState<string | null>(null)
		const [restriction, setRestriction] = useState<RestrictionCode | null>(null)
		const [busy, setBusy] = useState(false)
		const confirming = useRef(false)
		const supportConfirmation = useRef(false)
		const controller = useRef<AbortController | null>(null)
		const channelGeneration = useRef(runtime.memory.generation)
		const activeRestriction =
			restriction ??
			(state.phase === 'restricted' &&
			channel?.purpose === 'login' &&
			channelGeneration.current !== runtime.memory.generation
				? (state.error as RestrictionCode)
				: null)
		useEffect(() => {
			if (!activeRestriction) return
			setChannel(null)
			setBusy(false)
			setRestriction(activeRestriction)
		}, [activeRestriction])
		useEffect(() => {
			let disposed = false
			let interrupted = false
			let kind: 'unknown' | 'login' | 'support' = 'unknown'
			let hasChannel = false
			let previousUID = runtime.session?.currentUID()
			let identityObserved = false
			const close = (markInterrupted: boolean) => {
				if (markInterrupted) interrupted = true
				controller.current?.abort()
				controller.current = null
				hasChannel = false
				setChannel(null)
				setBusy(false)
				setRetry(null)
				confirming.current = false
				if (markInterrupted)
					setError(
						'確認が中断されました。下のリンクから手続きをやり直してください。',
					)
			}
			const load = () => {
				if (
					disposed ||
					interrupted ||
					controller.current ||
					hasChannel ||
					kind === 'support'
				)
					return
				const c = new AbortController()
				controller.current = c
				setError(null)
				setRetry((previous) => previous && 'checking')
				void runtime
					.channel(c.signal)
					.then((data) => {
						if (disposed || c.signal.aborted || controller.current !== c) return
						channelGeneration.current = runtime.memory.generation
						kind = data.purpose
						supportConfirmation.current = data.purpose === 'support'
						setFlow(data.purpose)
						setRetry(null)
						if (data.purpose === 'support') {
							hasChannel = true
							setChannel(data)
							runtime.maintenance.setRouteActive(false)
							return
						}
						privacyServices.analytics.event('channel_confirmation_viewed')
						const current = runtime.maintenance.getSnapshot()
						if (current.phase === 'normal') {
							hasChannel = true
							setChannel(data)
						} else {
							controller.current = null
							if (current.phase === 'active')
								void router.navigate({ to: '/maintenance', replace: true })
						}
					})
					.catch((e) => {
						if (disposed || c.signal.aborted || controller.current !== c) return
						controller.current = null
						setRetry(null)
						if (
							runtime.maintenance.getSnapshot().phase === 'active' ||
							(e instanceof RequestError && e.code === 'MAINTENANCE_ACTIVE')
						) {
							void router.navigate({ to: '/maintenance', replace: true })
							return
						}
						const foundRestriction = restrictionFrom(e)
						if (foundRestriction) {
							setChannel(null)
							setRestriction(foundRestriction)
							return
						}
						if (
							e instanceof RequestError &&
							e.code.startsWith('OAUTH_TRANSACTION_')
						) {
							void router.navigate({
								to: '/login',
								search: { error: 'oauth_state_invalid', logout: true },
								replace: true,
							})
						} else {
							if (e instanceof RequestError && e.code.startsWith('SUPPORT_'))
								setFlow('support')
							if (isTemporaryFailure(e)) setRetry('ready')
							setError(message(e))
						}
					})
			}
			const maintenanceChanged = () => {
				const current = runtime.maintenance.getSnapshot()
				if (interrupted) return
				if (kind !== 'login') return
				if (current.phase !== 'normal') close(false)
				if (current.phase === 'active')
					void router.navigate({ to: '/maintenance', replace: true })
				else if (current.phase === 'normal') load()
			}
			const unsubscribe = runtime.session?.subscribe((uid) => {
				if (!identityObserved) {
					identityObserved = true
					previousUID = uid
					return
				}
				if (uid !== previousUID && supportConfirmation.current) close(true)
				previousUID = uid
			})
			const unsubscribeMaintenance =
				runtime.maintenance.subscribe(maintenanceChanged)
			const pagehide = () => close(true)
			const pageshow = (event: PageTransitionEvent) => {
				if (event.persisted) close(true)
			}
			window.addEventListener('pagehide', pagehide)
			window.addEventListener('pageshow', pageshow)
			reload.current = load
			load()
			return () => {
				disposed = true
				controller.current?.abort()
				unsubscribe?.()
				unsubscribeMaintenance()
				window.removeEventListener('pagehide', pagehide)
				window.removeEventListener('pageshow', pageshow)
			}
		}, [])
		const confirm = async () => {
			if (!channel || confirming.current || !controller.current) return
			confirming.current = true
			const currentController = controller.current
			setBusy(true)
			setError(null)
			try {
				const result = await runtime.confirm(
					channel.confirmationRef,
					currentController.signal,
					channel.purpose,
				)
				if (
					controller.current === currentController &&
					!currentController.signal.aborted
				) {
					if (result.purpose === 'support') {
						receipt.set(result.requestRef, result.supportRequestRef)
						await router.navigate({ to: '/contact' })
					} else {
						forgetReloadedPolicy()
						privacyServices.analytics.event('login')
						// 使い終わった確認の画面を履歴に残すと、「戻る」で期限切れの案内が出る。
						await router.navigate({ to: '/mypage', replace: true })
					}
				}
			} catch (e) {
				if (
					controller.current === currentController &&
					!currentController.signal.aborted
				) {
					setChannel(null)
					if (
						channel.purpose === 'login' &&
						e instanceof RequestError &&
						e.code === 'MAINTENANCE_ACTIVE'
					) {
						void router.navigate({ to: '/maintenance', replace: true })
						return
					}
					const restriction = restrictionFrom(e)
					if (restriction) setRestriction(restriction)
					else
						setError(
							channel.purpose === 'support'
								? supportMessage(e)
								: isPolicyOutdated(e)
									? outdatedLoginGuidance
									: message(e),
						)
					setBusy(false)
					confirming.current = false
				}
			}
		}
		if (maintenance.phase === 'active' && channel?.purpose !== 'support')
			return <MaintenancePage />
		if (maintenance.phase !== 'normal' && channel?.purpose !== 'support')
			return <MaintenanceGatePending />
		return (
			<main
				ref={main}
				className="main-content public-page channel-confirm-page"
			>
				{activeRestriction ? (
					<RestrictionNotice code={activeRestriction} />
				) : (
					<section className="channel-confirm">
						<h1>YouTubeチャンネルを確認</h1>
						{channel?.purpose === 'support' ||
						(maintenance.phase === 'normal' && channel) ? (
							<>
								{channel.purpose === 'support' ? (
									<>
										<p>
											ご依頼の内容：
											{supportPurposeLabel[channel.supportPurpose]}
										</p>
										<p>
											このチャンネルの依頼について、本人確認だけを完了します。次の画面に表示される参照番号を、本人確認のリンクが届いたメールに返信していただいたあと、対応を進めます。
										</p>
										{channel.supportPurpose === 'disclosure' && (
											<p>開示内容は、依頼を受け付けた連絡先にお送りします。</p>
										)}
										<p className="notice">{supportGuidance}</p>
									</>
								) : (
									<p>
										作業部屋で使っているYouTubeチャンネルか、ご確認ください。
									</p>
								)}
								<div className="card channel-identity">
									<div className="channel-avatar">
										<AccountAvatar url={channel.avatarUrl} />
									</div>
									<p className="account-name">{channel.displayName}</p>
									{channel.handle && <p className="muted">{channel.handle}</p>}
								</div>
								<button
									className="button primary full-width"
									type="button"
									disabled={busy}
									onClick={() => void confirm()}
								>
									{busy
										? '手続きを完了しています…'
										: channel.purpose === 'support'
											? 'この依頼の本人確認を完了する'
											: 'このチャンネルでログイン'}
								</button>
							</>
						) : (
							<>
								{/* 読み上げが落ちないよう、roleを切り替えず要素を分けて残す。 */}
								<p role="status">{!error && 'チャンネルを確認しています…'}</p>
								<p role="alert">{error}</p>
								{retry && (
									<button
										// 要素が完了ボタンに使い回されると、フォーカスごと移り、続けて押した
										// キーで本人確認を完了してしまう。keyで別の要素にする。
										key="retry"
										className="button primary full-width"
										type="button"
										// disabledにするとフォーカスが外れる。確認中の二重送信はloadが防ぐ。
										aria-disabled={retry === 'checking'}
										onClick={() => {
											retried.current = true
											reload.current()
										}}
									>
										{retry === 'checking' ? '確認しています…' : '再試行'}
									</button>
								)}
								{/* 断られたのは、始めたときに同意した版が古いため。この画面の版は新しいこともあるので、
								再読み込みの記録は使わない。古い画面が残らないよう、ログイン画面は新しく読み込む。 */}
								{error === outdatedLoginGuidance && (
									<button
										className="button primary full-width"
										type="button"
										onClick={() => location.replace(freshLoginURL)}
									>
										ログインからやり直す
									</button>
								)}
							</>
						)}
						{flow === 'unknown' && error && (
							<Link className="manage-link" to="/contact">
								ご依頼の本人確認の場合は、お問い合わせへ
							</Link>
						)}
						{supportFlow ? (
							<Link className="manage-link" to="/contact">
								お問い合わせへ戻る
							</Link>
						) : (
							error !== outdatedLoginGuidance && (
								<Link
									className="manage-link"
									to="/login"
									search={{ logout: true }}
								>
									ログインからやり直す
								</Link>
							)
						)}
					</section>
				)}
			</main>
		)
	}
	function PrivatePage() {
		const state = useMemory()
		const maintenance = useMaintenance()
		const openCookieSettings = useContext(CookieSettings)
		if (maintenance.phase === 'active')
			return <Navigate to="/maintenance" replace />
		if (maintenance.phase !== 'normal') return <MaintenanceGatePending />
		if (state.phase === 'anonymous')
			return <Navigate to="/login" search={{ logout: true }} replace />
		if (state.phase === 'restricted')
			return (
				<main className="main-content public-page">
					<RestrictionNotice code={state.error as RestrictionCode} />
				</main>
			)
		if (state.error === SESSION_UNCONFIRMED) return <SessionUnconfirmed />
		return (
			<MyPageView
				state={state}
				refresh={() => void runtime.memory.refresh(true)}
				logout={() => void runtime.memory.logout()}
				cookieSettings={openCookieSettings}
				liveURL={liveURL}
				retryWait={() => runtime.memory.manualRetryWait}
				months={runtime.months && <MonthCards memory={runtime.months} />}
			/>
		)
	}
	function AccountManage() {
		const state = useMemory()
		const maintenance = useMaintenance()
		if (maintenance.phase === 'active')
			return <Navigate to="/maintenance" replace />
		if (maintenance.phase !== 'normal') return <MaintenanceGatePending />
		if (state.phase === 'anonymous') return <Navigate to="/login" replace />
		if (state.phase === 'restricted')
			return (
				<main className="main-content public-page">
					<RestrictionNotice code={state.error as RestrictionCode} />
				</main>
			)
		if (state.error === SESSION_UNCONFIRMED) return <SessionUnconfirmed />
		if (state.phase !== 'authenticated')
			return (
				<main className="main-content public-page">
					<p role="status">ログイン状態を確認しています…</p>
				</main>
			)
		return (
			<main className="main-content public-page">
				<Link to="/mypage">マイページへ戻る</Link>
				<section className="card">
					<h1>アカウント管理</h1>
					<p>
						ログアウト、連携の解除、Google側のアクセス許可の取り消し、保存データの削除は、それぞれ別の操作です。
					</p>
					<button
						className="button"
						type="button"
						onClick={() => void runtime.memory.logout()}
					>
						ログアウト
					</button>
					<UnlinkSection unlink={() => runtime.unlink()} />
					<details>
						<summary>Google側のアクセス許可</summary>
						<p>
							Googleの許可を取り消しても、マイページのログイン状態は自動では終了しません。この端末は上の「ログアウト」で、ほかの端末も含めたすべてのログインは「連携を解除する」で終了できます。
						</p>
						<ExternalLink href="https://myaccount.google.com/connections">
							Googleアカウントの接続設定
						</ExternalLink>
					</details>
					<details>
						<summary>保存データについて</summary>
						<p>
							ログアウト、連携の解除、Google側の許可の取り消しだけでは、保存済みの作業履歴は削除されません。削除をご希望の場合は、まずお問い合わせからご連絡ください。
						</p>
						<p>
							ご依頼を受け付けた後、原則として、通常のログインとは別にGoogleの認証手続きで対象のYouTubeチャンネルを確認します。認証手続きを利用できない場合は、個別の確認方法をご案内します。
						</p>
						<Link to="/contact">保存データの削除について問い合わせる</Link>
					</details>
				</section>
			</main>
		)
	}
	function Contact() {
		const supportError = useRouterState({
			select: (state) => {
				const value = (state.location.search as Record<string, unknown>)
					.supportError
				return (
					value === true ||
					(typeof value === 'string' && supportOAuthErrors.has(value))
				)
			},
		})
		const receipt = useContext(SupportReceipt)
		return (
			<ContactPage supportError={supportError} proofRef={receipt.proofRef} />
		)
	}
	function MaintenancePage() {
		const maintenance = useMaintenance()
		const heading = useRef<HTMLHeadingElement>(null)
		useEffect(() => heading.current?.focus(), [])
		const unknown = maintenance.phase === 'unknown'
		const checking = maintenance.phase === 'checking'
		return (
			<main className="main-content public-page maintenance-page">
				<section
					className="card maintenance-card"
					aria-labelledby="maintenance-heading"
					aria-live="polite"
				>
					<h1 id="maintenance-heading" ref={heading} tabIndex={-1}>
						{unknown
							? '現在、マイページの状態を確認できません'
							: checking
								? 'マイページの状態を確認しています'
								: 'ただいまメンテナンス中です'}
					</h1>
					<p>
						{unknown
							? '通信状況を確認して、もう一度お試しください。'
							: checking
								? '確認が終わるまで、この画面でお待ちください。'
								: '詳しくはお知らせをご確認ください。'}
					</p>
					{maintenance.phase === 'active' && maintenanceAnnouncementURL && (
						<div className="maintenance-announcement">
							<ExternalLink href={maintenanceAnnouncementURL}>
								お知らせを見る
							</ExternalLink>
						</div>
					)}
					{(unknown || maintenance.phase === 'active') && (
						<div className="maintenance-recovery">
							<button
								className="button"
								type="button"
								onClick={() => void runtime.maintenance.check()}
							>
								状態を再確認
							</button>
						</div>
					)}
				</section>
			</main>
		)
	}
	const root = createRootRoute({
		component: Root,
		notFoundComponent: () => (
			<main className="main-content public-page">
				<h1>ページが見つかりません</h1>
				<Link to="/">トップへ戻る</Link>
			</main>
		),
	})
	const loginRoute = createRoute({
		getParentRoute: () => root,
		path: '/login',
		component: Login,
		validateSearch: (raw: Record<string, unknown>): LoginSearch => ({
			supportInvalid:
				(raw.supportInvalid === true || raw.supportChallenge !== undefined) &&
				!(
					typeof raw.supportChallenge === 'string' &&
					isOpaqueReference(raw.supportChallenge)
				)
					? true
					: undefined,
			error: typeof raw.error === 'string' ? raw.error.slice(0, 64) : undefined,
			logout: raw.logout === true || raw.logout === 'true' ? true : undefined,
			supportChallenge:
				typeof raw.supportChallenge === 'string' &&
				isOpaqueReference(raw.supportChallenge)
					? raw.supportChallenge
					: undefined,
		}),
	})
	const contactRoute = createRoute({
		getParentRoute: () => root,
		path: '/contact',
		component: Contact,
		validateSearch: (raw: Record<string, unknown>): ContactSearch => ({
			supportError:
				raw.supportError === true ||
				(typeof raw.supportError === 'string' &&
					supportOAuthErrors.has(raw.supportError))
					? true
					: undefined,
		}),
	})
	const routes = [
		createRoute({
			getParentRoute: () => root,
			path: '/',
			component: PublicHomePage,
		}),
		loginRoute,
		createRoute({
			getParentRoute: () => root,
			path: '/login/channel-confirm',
			component: ChannelConfirm,
		}),
		createRoute({
			getParentRoute: () => root,
			path: '/mypage',
			component: PrivatePage,
		}),
		createRoute({
			getParentRoute: () => root,
			path: '/mypage/account',
			component: AccountManage,
		}),
		createRoute({
			getParentRoute: () => root,
			// Google OAuthの同意画面から公開済みの旧URL。本文は正規ページへ集約する。
			path: '/privacy_policy',
			beforeLoad: () => {
				throw redirect({ to: '/privacy', replace: true })
			},
		}),
		createRoute({
			getParentRoute: () => root,
			path: '/privacy',
			component: PrivacyPolicy,
		}),
		createRoute({
			getParentRoute: () => root,
			path: '/terms',
			component: TermsOfUse,
		}),
		contactRoute,
		createRoute({
			getParentRoute: () => root,
			path: '/maintenance',
			component: MaintenancePage,
		}),
	]
	const router = createRouter({
		routeTree: root.addChildren(routes),
		history,
		scrollRestoration: false,
		getScrollRestorationKey: (location) => location.state.__TSR_key ?? 'public',
	})
	return router
}
