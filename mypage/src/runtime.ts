import {
	checkedJSON,
	createLoader,
	ResponseTimeoutError,
	type TokenSource,
} from './features/mypage/client'
import {
	isTemporaryFailure,
	LINK_REMOVED,
	MyPageMemory,
	RequestError,
	restrictionFrom,
} from './features/mypage/memory'
import { createMonthLoader, MonthMemory } from './features/mypage/month/memory'
import { linkSignals } from './lib/abort-signal'
import { isOpaqueReference } from './lib/opaque-reference'
import { MaintenanceMonitor } from './maintenance'

export type BrowserSession = TokenSource & {
	subscribe: (listener: (uid: string | null) => void) => () => void
	recheck: () => Promise<string | null>
	signIn: (customToken: string) => Promise<string>
	signOut: () => Promise<void>
}
export type SupportPurpose = 'delete' | 'revoke' | 'disclosure'
type ConfirmationResult =
	| { purpose: 'login' }
	| { purpose: 'support'; requestRef: string; supportRequestRef?: string }
export type ChannelConfirmation = (
	| { purpose: 'login' }
	| { purpose: 'support'; supportPurpose: SupportPurpose }
) & {
	displayName: string
	handle: string | null
	avatarUrl: string | null
	confirmationRef: string
}

// 保存済みのログインを一時的に確認できないときの、自動の再試行の間隔。使い切ったら手動だけにする。
const SESSION_RETRY_DELAYS_MS = [10_000, 30_000, 60_000, 120_000]
const SESSION_RETRY_MIN_INTERVAL_MS = 2_000
// ログインの開始では、初めての訪問でApp Checkの部品の読み込みも待つため、ほかの通信より長く待つ。
const LOGIN_START_TIMEOUT_MS = 20_000

export class BrowserRuntime {
	readonly memory: MyPageMemory
	// 月の記録。ログインを扱えない（sessionがない）ときだけnull。
	readonly months: MonthMemory | null
	readonly maintenance: MaintenanceMonitor
	readonly session: BrowserSession | null
	readonly policy: { privacy: string; terms: string }
	readonly unavailable: string | null
	private request: typeof fetch
	private completingSession = false
	private active = false
	private authObserved = false
	private authGeneration = 0
	private confirmationGeneration = 0
	private normalOAuthGeneration = 0
	private observedUID: string | null | undefined
	private reconciledGeneration = -1
	private restoringController: AbortController | null = null
	private restoringIdentity: {
		uid: string
		auth: number
		confirmation: number
	} | null = null
	// 一時的に確認できず、ログアウトせずに再試行を待っているログイン。
	// pagehideやメンテナンス確認で画面を閉じても残し、同じログインの復帰では
	// 待機期限と回数を引き継ぐ。本人が変わるかログアウトを始めたら捨てる。
	private heldSession: {
		uid: string
		auth: number
		confirmation: number
		memory: number
		automaticRetries: number
		manualAt: number
		manualMonoAt: number
		// atは端末の時計、monoAtは端末の時計に左右されないperformance.now()基準の期限。
		automatic: { at: number; monoAt: number } | null
		forceAppCheck: boolean
	} | null = null
	private sessionRetryTimer: ReturnType<typeof setTimeout> | null = null
	private supportController: AbortController | null = null
	private lifecycleGeneration = 0

	private invalidateSupport() {
		this.supportController?.abort()
		this.supportController = null
	}

	private invalidateNormalOAuth() {
		this.normalOAuthGeneration++
		this.confirmationGeneration++
	}

	private normalOAuthError() {
		return new RequestError(
			503,
			this.maintenance.getSnapshot().phase === 'active'
				? 'MAINTENANCE_ACTIVE'
				: 'TEMPORARY_UNAVAILABLE',
		)
	}

	constructor(
		session: BrowserSession | null,
		policy: { privacy: string; terms: string },
		request: typeof fetch = fetch,
		unavailable: string | null = null,
	) {
		this.session = session
		this.observedUID = session?.currentUID() ?? null
		this.policy = policy
		this.request = (input, init) => request(input, init)
		this.unavailable = unavailable
		this.maintenance = new MaintenanceMonitor(this.request, (phase) => {
			this.invalidateNormalOAuth()
			this.restoringController?.abort()
			this.memory.enterMaintenance(
				phase === 'active' ? 'MAINTENANCE_ACTIVE' : 'TEMPORARY_UNAVAILABLE',
			)
		})
		this.memory = new MyPageMemory(
			session
				? createLoader(session, request)
				: async () => {
						throw new RequestError(503, 'TEMPORARY_UNAVAILABLE')
					},
			async () => {
				this.heldSession = null
				await session?.signOut()
			},
			Date.now,
			() => this.maintenance.markActive(),
		)
		this.months = session
			? new MonthMemory(createMonthLoader(session, this.request), this.memory)
			: null
	}

	private observeIdentity(uid: string | null) {
		if (uid !== this.observedUID) {
			this.invalidateSupport()
			this.observedUID = uid
			this.authGeneration++
		}
	}

	private async completeSession(
		uid: string,
		signal: AbortSignal,
		ownsSession: () => boolean,
		attempts = 3,
		forceAppCheck = false,
	) {
		let forced = forceAppCheck
		for (let attempt = 0; attempt < attempts; attempt++) {
			if (signal.aborted || !ownsSession())
				throw new RequestError(401, 'AUTH_REQUIRED')
			try {
				const response = await this.call(
					'/api/auth/session/complete',
					'POST',
					undefined,
					signal,
					uid,
					forced,
				)
				if (response !== null)
					throw new RequestError(503, 'TEMPORARY_UNAVAILABLE')
				if (signal.aborted || !ownsSession())
					throw new RequestError(401, 'AUTH_REQUIRED')
				return
			} catch (error) {
				if (
					error instanceof RequestError &&
					error.code === 'MAINTENANCE_ACTIVE'
				)
					throw error
				// データ取得と同じく、App Checkの拒否ではトークンを取り直してから確認する。
				const renewAppCheck =
					error instanceof RequestError &&
					error.code === 'APP_CHECK_REQUIRED' &&
					!forced
				if (renewAppCheck) forced = true
				if (
					!(error instanceof RequestError) ||
					(error.status < 500 && !renewAppCheck) ||
					attempt === attempts - 1 ||
					signal.aborted ||
					!ownsSession()
				)
					throw error
				await new Promise<void>((resolve) =>
					setTimeout(resolve, 500 * (attempt + 1)),
				)
			}
		}
	}

	// 本人の切替・ログアウト・メンテナンス・pagehideの後は、待っていた再試行を動かさない。
	private currentHeldSession() {
		const held = this.heldSession
		return held &&
			this.active &&
			!this.completingSession &&
			held.auth === this.authGeneration &&
			held.confirmation === this.confirmationGeneration &&
			held.memory === this.memory.generation &&
			this.session?.currentUID() === held.uid
			? held
			: null
	}

	private recordHeldSession(
		uid: string,
		automaticRetries: number,
		retryAfter: number,
		forceAppCheck: boolean,
	) {
		const now = Date.now()
		const cooldown = retryAfter * 1000
		const manualWait = Math.max(SESSION_RETRY_MIN_INTERVAL_MS, cooldown)
		const delay = SESSION_RETRY_DELAYS_MS[automaticRetries]
		const automaticWait = delay === undefined ? null : Math.max(delay, cooldown)
		this.heldSession = {
			uid,
			auth: this.authGeneration,
			confirmation: this.confirmationGeneration,
			memory: this.memory.generation,
			automaticRetries,
			manualAt: now + manualWait,
			manualMonoAt: performance.now() + manualWait,
			automatic:
				automaticWait === null
					? null
					: {
							at: now + automaticWait,
							monoAt: performance.now() + automaticWait,
						},
			forceAppCheck,
		}
		this.scheduleSessionRetry()
	}

	private holdSession(
		uid: string,
		automaticRetries: number,
		error: RequestError,
	) {
		this.memory.holdSession()
		this.recordHeldSession(
			uid,
			automaticRetries,
			error.retryAfter,
			error.code === 'APP_CHECK_REQUIRED',
		)
	}

	private scheduleSessionRetry() {
		if (this.sessionRetryTimer !== null) clearTimeout(this.sessionRetryTimer)
		this.sessionRetryTimer = null
		const held = this.currentHeldSession()
		if (
			!held ||
			held.automatic === null ||
			this.restoringController ||
			document.visibilityState !== 'visible' ||
			navigator.onLine === false
		)
			return
		this.sessionRetryTimer = setTimeout(
			() => {
				this.sessionRetryTimer = null
				const current = this.currentHeldSession()
				if (current && !this.restoringController)
					this.checkSession(
						current.uid,
						1,
						current.automaticRetries + 1,
						current.forceAppCheck,
					)
			},
			// 端末の時計を戻されても、待ち時間の長さ以上は待たせない。
			Math.max(
				0,
				Math.min(
					held.automatic.at - Date.now(),
					held.automatic.monoAt - performance.now(),
				),
			),
		)
	}

	// 画面の「再試行」から呼ぶ。まだ確認を始められない待ち時間の間はfalseを返す。
	retrySession() {
		const held = this.currentHeldSession()
		if (!held) {
			if (this.memory.holdingSession)
				this.restoreIdentity(this.session?.currentUID() ?? null)
			return true
		}
		if (this.restoringController) return true
		// 端末の時計を戻されても、待ち時間の長さ以上は待たせない。
		if (Date.now() < held.manualAt && performance.now() < held.manualMonoAt)
			return false
		this.checkSession(held.uid, 1, held.automaticRetries, held.forceAppCheck)
		return true
	}

	private restoreIdentity(uid: string | null) {
		if (!this.maintenance.allowsPrivateRestore()) {
			this.restoringController?.abort()
			this.restoringController = null
			this.restoringIdentity = null
			this.memory.enterMaintenance(
				this.maintenance.getSnapshot().phase === 'active'
					? 'MAINTENANCE_ACTIVE'
					: 'TEMPORARY_UNAVAILABLE',
			)
			return
		}
		const pending = this.restoringIdentity
		if (
			uid &&
			this.active &&
			!this.completingSession &&
			!this.memory.isRestricted(uid) &&
			this.restoringController &&
			!this.restoringController.signal.aborted &&
			pending?.uid === uid &&
			pending.auth === this.authGeneration &&
			pending.confirmation === this.confirmationGeneration
		)
			return
		// 同じ本人の通知が重なっても、再試行の間隔と上限を最初からやり直さない。
		if (uid && this.currentHeldSession()?.uid === uid) return
		this.restoringController?.abort()
		this.restoringController = null
		this.restoringIdentity = null
		if (
			this.heldSession?.uid !== uid ||
			this.heldSession.auth !== this.authGeneration
		)
			this.heldSession = null
		this.scheduleSessionRetry()
		if (!this.active || this.completingSession) return
		if (this.memory.isRestricted(uid)) return
		if (!uid) {
			this.memory.setIdentity(null)
			return
		}
		if (this.reconciledGeneration === this.authGeneration) {
			this.heldSession = null
			this.memory.setIdentity(uid)
			return
		}
		if (this.heldSession) {
			this.memory.holdSession()
			this.heldSession = {
				...this.heldSession,
				confirmation: this.confirmationGeneration,
				memory: this.memory.generation,
			}
			this.scheduleSessionRetry()
			return
		}
		this.memory.suspend()
		this.checkSession(uid, 3, 0)
	}

	private checkSession(
		uid: string,
		attempts: number,
		automaticRetries: number,
		forceAppCheck = false,
	) {
		const controller = new AbortController()
		this.restoringController = controller
		// 結果を受け取る前にpagehideなどで中断されても、この確認を1回に数える。
		if (this.currentHeldSession())
			this.recordHeldSession(uid, automaticRetries, 0, forceAppCheck)
		this.scheduleSessionRetry()
		this.memory.markSessionChecking()
		const memoryGeneration = this.memory.generation
		const identityGeneration = this.authGeneration
		const operation = this.confirmationGeneration
		this.restoringIdentity = {
			uid,
			auth: identityGeneration,
			confirmation: operation,
		}
		// 確認中にログアウト等へ進んでいたら、遅れて届いた結果でその表示を上書きしない。
		const ownsSession = () =>
			this.restoringController === controller &&
			memoryGeneration === this.memory.generation &&
			identityGeneration === this.authGeneration &&
			operation === this.confirmationGeneration &&
			this.session?.currentUID() === uid
		void this.completeSession(
			uid,
			controller.signal,
			ownsSession,
			attempts,
			forceAppCheck,
		)
			.then(() => {
				if (!this.active || controller.signal.aborted || !ownsSession()) return
				this.reconciledGeneration = identityGeneration
				this.heldSession = null
				this.memory.setIdentity(uid)
			})
			.catch(async (error) => {
				if (!controller.signal.aborted && ownsSession()) {
					const restriction = restrictionFrom(error)
					if (restriction) this.memory.restrict(restriction, uid)
					else if (
						error instanceof RequestError &&
						error.code === 'MAINTENANCE_ACTIVE'
					) {
						// 共通のリクエスト処理で、個人データは既に消去済みである。
					} else if (isTemporaryFailure(error)) {
						// ここに含まれない失敗は、失効としてログアウトする。
						this.restoringController = null
						this.restoringIdentity = null
						this.holdSession(uid, automaticRetries, error)
					} else
						await this.memory.logout(
							error instanceof RequestError ? error.code : undefined,
						)
				}
			})
			.finally(() => {
				if (this.restoringController === controller) {
					this.restoringController = null
					this.restoringIdentity = null
				}
			})
	}

	mount() {
		const unmountMaintenance = this.mountMaintenance()
		const unmountSession = this.mountSession()
		return () => {
			unmountSession()
			unmountMaintenance()
		}
	}

	mountMaintenance() {
		const unmount = this.maintenance.mount()
		// 通信できずに状態を確認できなかった画面は、通信が戻ったら確認し直す。
		const online = () => {
			if (this.maintenance.getSnapshot().phase === 'unknown')
				void this.maintenance.check()
		}
		window.addEventListener('online', online)
		return () => {
			window.removeEventListener('online', online)
			unmount()
		}
	}

	resumeAfterMaintenance() {
		if (this.maintenance.getSnapshot().phase !== 'normal') return
		// メンテナンス確認が先に終わっても、Firebaseの初期値を待つ。
		if (this.session && !this.authObserved) return
		this.memory.resumeAfterMaintenance()
		if (this.active && !this.completingSession)
			this.restoreIdentity(this.session?.currentUID() ?? null)
	}

	mountSession() {
		if (!this.session) {
			this.memory.setIdentity(null)
			return () => this.memory.dispose()
		}
		const session = this.session
		const detachMonths = this.months?.attach()
		// メンテナンスと認証初期化は独立した非同期処理である。
		// 認証監視が初期値を返すまでページを初期化中に保ち、
		// 保存済みセッションの遅い復元をログアウトと誤認しない。
		this.memory.suspend()
		this.authObserved = false
		let active = true
		this.active = true
		let generation = 0
		const visible = () => {
			this.memory.setVisible(document.visibilityState === 'visible')
			this.scheduleSessionRetry()
		}
		const network = () => {
			this.memory.setOnline(navigator.onLine !== false)
			this.scheduleSessionRetry()
		}
		network()
		visible()
		const unsubscribe = session.subscribe((uid) => {
			this.authObserved = true
			// 表示・取得の停止中も、本人の切替を追跡する。
			this.observeIdentity(uid)
			if (active && !this.completingSession) this.restoreIdentity(uid)
		})
		const hide = () => {
			this.lifecycleGeneration++
			this.invalidateSupport()
			active = false
			this.active = false
			this.restoringController?.abort()
			this.scheduleSessionRetry()
			generation++
			this.memory.suspend()
		}
		const show = () => {
			network()
			this.memory.setVisible(document.visibilityState === 'visible')
			active = true
			this.active = true
			const current = ++generation
			void session
				.recheck()
				.then((uid) => {
					if (
						active &&
						!this.completingSession &&
						current === generation &&
						session.currentUID() === uid
					)
						this.restoreIdentity(uid)
				})
				.catch(() => {
					if (active && current === generation) this.memory.setIdentity(null)
				})
		}
		visible()
		document.addEventListener('visibilitychange', visible)
		window.addEventListener('pagehide', hide)
		window.addEventListener('pageshow', show)
		window.addEventListener('online', network)
		window.addEventListener('offline', network)
		return () => {
			this.lifecycleGeneration++
			this.invalidateSupport()
			active = false
			this.active = false
			this.restoringController?.abort()
			this.heldSession = null
			this.scheduleSessionRetry()
			generation++
			unsubscribe()
			document.removeEventListener('visibilitychange', visible)
			window.removeEventListener('pagehide', hide)
			window.removeEventListener('pageshow', show)
			window.removeEventListener('online', network)
			window.removeEventListener('offline', network)
			this.memory.dispose()
			detachMonths?.()
		}
	}

	private async call(
		path: string,
		method: 'GET' | 'POST',
		body: unknown,
		signal: AbortSignal,
		uid?: string,
		forceAppCheck = false,
		timeoutMs = 8000,
	) {
		const session = this.session
		if (!session) throw new RequestError(503, 'TEMPORARY_UNAVAILABLE')
		const timeout = AbortSignal.timeout(timeoutMs)
		const { signal: budget, release } = linkSignals([signal, timeout])
		let onAbort: () => void = () => {}
		const aborted = new Promise<never>((_, reject) => {
			onAbort = () =>
				reject(
					timeout.aborted && !signal.aborted
						? new ResponseTimeoutError()
						: new RequestError(503, 'TEMPORARY_UNAVAILABLE'),
				)
			budget.addEventListener('abort', onAbort, { once: true })
			if (budget.aborted) onAbort()
		})
		const work = async () => {
			const headers: Record<string, string> = {
				'X-Firebase-AppCheck': await session.appCheck(forceAppCheck),
			}
			if (uid)
				headers.Authorization = `Bearer ${await session.idToken(uid, false)}`
			if (body !== undefined) headers['Content-Type'] = 'application/json'
			if (budget.aborted || (uid && session.currentUID() !== uid))
				throw new RequestError(401, 'AUTH_REQUIRED')
			const result = await checkedJSON(
				await this.request(path, {
					method,
					headers,
					body: body === undefined ? undefined : JSON.stringify(body),
					signal: budget,
					credentials: 'same-origin',
					cache: 'no-store',
				}),
			)
			if (budget.aborted || (uid && session.currentUID() !== uid))
				throw new RequestError(401, 'AUTH_REQUIRED')
			return result
		}
		try {
			return await Promise.race([work(), aborted])
		} catch (error) {
			if (error instanceof RequestError) {
				if (error.code === 'MAINTENANCE_ACTIVE') this.memory.enterMaintenance()
				throw error
			}
			throw new RequestError(503, 'TEMPORARY_UNAVAILABLE')
		} finally {
			budget.removeEventListener('abort', onAbort)
			release()
		}
	}

	// 連携を解除し、この端末もログアウトする。解除できたか分からないときだけ例外を投げる。
	async unlink() {
		const uid = this.session?.currentUID() ?? null
		if (!uid) return
		// 取得が解除後の拒否を受け取り、期限切れとして案内するのを防ぐ。
		this.months?.pause()
		try {
			await this.unlinkAccount(uid)
		} finally {
			this.months?.resume()
		}
	}

	private async unlinkAccount(uid: string) {
		this.memory.cancelRefresh()
		const memoryGeneration = this.memory.generation
		const signal = new AbortController().signal
		let failure: unknown = null
		try {
			try {
				await this.call('/api/auth/unlink', 'POST', undefined, signal, uid)
			} catch (error) {
				if (
					!(error instanceof RequestError) ||
					error.code !== 'APP_CHECK_REQUIRED'
				)
					throw error
				await this.call(
					'/api/auth/unlink',
					'POST',
					undefined,
					signal,
					uid,
					true,
				)
			}
		} catch (error) {
			failure = error
		}
		// 待っている間に本人が変わったりログアウトしたりしたら、今の画面を上書きしない。
		if (
			memoryGeneration !== this.memory.generation ||
			this.session?.currentUID() !== uid
		)
			return
		const code = failure instanceof RequestError ? failure.code : null
		// 前の試みの応答だけが届かなかった場合も、連携はもうないので解除済みとして扱う。
		if (failure === null || code === 'WEB_ACCOUNT_REQUIRED') {
			await this.memory.logout(LINK_REMOVED)
			return
		}
		const restriction = restrictionFrom(failure)
		if (restriction) this.memory.restrict(restriction, uid)
		else if (code === 'AUTH_REQUIRED') await this.memory.logout(code)
		else throw failure
	}

	async start(signal: AbortSignal, supportChallenge?: string) {
		if (supportChallenge !== undefined && !isOpaqueReference(supportChallenge))
			throw new RequestError(400, 'SUPPORT_CHALLENGE_INVALID')
		const normalOAuthGeneration = this.normalOAuthGeneration
		const result = await this.call(
			'/api/auth/youtube/start',
			'POST',
			{
				...(supportChallenge === undefined ? {} : { supportChallenge }),
				privacyPolicyVersion: this.policy.privacy,
				privacyAccepted: true,
				termsVersion: this.policy.terms,
				termsAccepted: true,
			},
			signal,
			undefined,
			false,
			LOGIN_START_TIMEOUT_MS,
		)
		if (signal.aborted) throw new RequestError(503, 'TEMPORARY_UNAVAILABLE')
		if (
			supportChallenge === undefined &&
			normalOAuthGeneration !== this.normalOAuthGeneration
		)
			throw this.normalOAuthError()
		if (
			!result ||
			typeof result !== 'object' ||
			!('authorizationUrl' in result) ||
			typeof result.authorizationUrl !== 'string'
		)
			throw new RequestError(503, 'TEMPORARY_UNAVAILABLE')
		const url = new URL(result.authorizationUrl)
		if (
			url.origin !== 'https://accounts.google.com' ||
			url.pathname !== '/o/oauth2/v2/auth' ||
			url.username ||
			url.password
		)
			throw new RequestError(503, 'TEMPORARY_UNAVAILABLE')
		return url.href
	}

	async channel(signal: AbortSignal): Promise<ChannelConfirmation> {
		const identityGeneration = this.authGeneration
		const lifecycleGeneration = this.lifecycleGeneration
		const memoryGeneration = this.memory.generation
		const normalOAuthGeneration = this.normalOAuthGeneration
		let result: unknown
		try {
			result = await this.call(
				'/api/auth/youtube/channel',
				'GET',
				undefined,
				signal,
			)
		} catch (error) {
			if (
				signal.aborted ||
				identityGeneration !== this.authGeneration ||
				lifecycleGeneration !== this.lifecycleGeneration
			)
				throw new RequestError(401, 'AUTH_REQUIRED')
			const restriction = restrictionFrom(error)
			if (restriction)
				this.memory.restrict(restriction, this.session?.currentUID() ?? null)
			throw error
		}
		if (
			signal.aborted ||
			identityGeneration !== this.authGeneration ||
			lifecycleGeneration !== this.lifecycleGeneration
		)
			throw new RequestError(401, 'AUTH_REQUIRED')
		if (
			!result ||
			typeof result !== 'object' ||
			!('purpose' in result) ||
			!(
				result.purpose === 'login' ||
				(result.purpose === 'support' &&
					'supportPurpose' in result &&
					['delete', 'revoke', 'disclosure'].includes(
						String(result.supportPurpose),
					))
			) ||
			!('confirmationRef' in result) ||
			typeof result.confirmationRef !== 'string' ||
			!isOpaqueReference(result.confirmationRef) ||
			!('displayName' in result) ||
			typeof result.displayName !== 'string' ||
			result.displayName === '' ||
			!('handle' in result) ||
			!(result.handle === null || typeof result.handle === 'string') ||
			!('avatarUrl' in result) ||
			!(
				result.avatarUrl === null ||
				(typeof result.avatarUrl === 'string' &&
					result.avatarUrl.startsWith('https://'))
			)
		)
			throw new RequestError(503, 'TEMPORARY_UNAVAILABLE')
		if (
			result.purpose === 'login' &&
			(normalOAuthGeneration !== this.normalOAuthGeneration || signal.aborted)
		)
			throw this.normalOAuthError()
		if (
			result.purpose === 'login' &&
			this.memory.getSnapshot().phase === 'restricted' &&
			memoryGeneration !== this.memory.generation
		)
			throw new RequestError(
				403,
				this.memory.getSnapshot().error ?? 'SERVICE_ACCESS_RESTRICTED',
			)
		const metadata = {
			displayName: result.displayName,
			handle: result.handle,
			avatarUrl: result.avatarUrl,
			confirmationRef: result.confirmationRef,
		}
		if (result.purpose === 'support' && 'supportPurpose' in result) {
			return {
				...metadata,
				purpose: 'support',
				supportPurpose: result.supportPurpose as SupportPurpose,
			}
		}
		return { ...metadata, purpose: 'login' }
	}

	async confirm(
		confirmationRef: string,
		signal: AbortSignal,
		purpose: 'login' | 'support' = 'login',
	): Promise<ConfirmationResult> {
		this.invalidateSupport()
		const supportController =
			purpose === 'support' ? new AbortController() : null
		this.supportController = supportController
		const identityGenerationAtStart = this.authGeneration
		const lifecycleGeneration = this.lifecycleGeneration
		const memoryGeneration = this.memory.generation
		const normalOAuthGeneration = this.normalOAuthGeneration
		const uidAtStart = this.session?.currentUID()
		const operation =
			purpose === 'login'
				? ++this.confirmationGeneration
				: this.confirmationGeneration
		if (purpose === 'login') this.restoringController?.abort()
		if (!isOpaqueReference(confirmationRef))
			throw new RequestError(400, 'INVALID_REQUEST')
		const support = supportController
			? linkSignals([signal, supportController.signal])
			: null
		const supportSignal = support?.signal ?? signal
		const ownsSupport = () =>
			!supportSignal.aborted &&
			this.supportController === supportController &&
			identityGenerationAtStart === this.authGeneration &&
			lifecycleGeneration === this.lifecycleGeneration &&
			this.session?.currentUID() === uidAtStart
		const ownsConfirmation = () =>
			!signal.aborted &&
			operation === this.confirmationGeneration &&
			normalOAuthGeneration === this.normalOAuthGeneration &&
			identityGenerationAtStart === this.authGeneration &&
			lifecycleGeneration === this.lifecycleGeneration &&
			memoryGeneration === this.memory.generation &&
			this.session?.currentUID() === uidAtStart
		let result: unknown
		try {
			result = await this.call(
				'/api/auth/youtube/confirm',
				'POST',
				{ confirmationRef },
				supportSignal,
			)
		} catch (error) {
			if (error instanceof RequestError && error.code === 'MAINTENANCE_ACTIVE')
				throw error
			if (
				purpose === 'login' &&
				normalOAuthGeneration !== this.normalOAuthGeneration
			)
				throw this.normalOAuthError()
			if (purpose === 'login' && !ownsConfirmation())
				throw new RequestError(401, 'AUTH_REQUIRED')
			const restriction = restrictionFrom(error)
			if (purpose === 'login' && restriction && ownsConfirmation())
				this.memory.restrict(restriction, uidAtStart ?? null)
			throw error
		} finally {
			support?.release()
		}
		if (signal.aborted) throw new RequestError(400, 'INVALID_REQUEST')
		if (purpose === 'support') {
			if (!ownsSupport()) throw new RequestError(400, 'INVALID_REQUEST')
			if (
				!result ||
				typeof result !== 'object' ||
				!('purpose' in result) ||
				result.purpose !== 'support' ||
				!('requestRef' in result) ||
				typeof result.requestRef !== 'string' ||
				!isOpaqueReference(result.requestRef) ||
				('supportRequestRef' in result &&
					(typeof result.supportRequestRef !== 'string' ||
						!isOpaqueReference(result.supportRequestRef) ||
						result.supportRequestRef === result.requestRef)) ||
				'customToken' in result
			)
				throw new RequestError(503, 'TEMPORARY_UNAVAILABLE')
			return {
				purpose: 'support',
				requestRef: result.requestRef,
				...('supportRequestRef' in result
					? { supportRequestRef: result.supportRequestRef as string }
					: {}),
			}
		}
		if (
			!result ||
			typeof result !== 'object' ||
			!('purpose' in result) ||
			result.purpose !== 'login' ||
			'requestRef' in result ||
			'supportRequestRef' in result ||
			!('customToken' in result) ||
			typeof result.customToken !== 'string' ||
			result.customToken === '' ||
			!this.session
		)
			throw new RequestError(503, 'TEMPORARY_UNAVAILABLE')
		if (!ownsConfirmation()) {
			if (normalOAuthGeneration !== this.normalOAuthGeneration)
				throw this.normalOAuthError()
			throw new RequestError(400, 'INVALID_REQUEST')
		}
		let uid: string
		this.completingSession = true
		this.memory.suspend(true)
		try {
			uid = await this.session.signIn(result.customToken)
		} catch {
			if (operation === this.confirmationGeneration) {
				this.completingSession = false
				this.restoreIdentity(this.session.currentUID())
			}
			throw new RequestError(401, 'AUTH_REQUIRED')
		}
		if (
			operation !== this.confirmationGeneration ||
			normalOAuthGeneration !== this.normalOAuthGeneration ||
			lifecycleGeneration !== this.lifecycleGeneration ||
			this.session.currentUID() !== uid
		) {
			this.completingSession = false
			if (this.session.currentUID() === uid) await this.memory.logout()
			throw this.normalOAuthError()
		}
		this.observeIdentity(uid)
		const identityGeneration = this.authGeneration
		const ownsSession = () =>
			operation === this.confirmationGeneration &&
			normalOAuthGeneration === this.normalOAuthGeneration &&
			identityGeneration === this.authGeneration &&
			lifecycleGeneration === this.lifecycleGeneration &&
			this.session?.currentUID() === uid
		const ownsSignedInIdentity = () =>
			identityGeneration === this.authGeneration &&
			lifecycleGeneration === this.lifecycleGeneration &&
			this.session?.currentUID() === uid
		try {
			await this.completeSession(uid, signal, ownsSession)
			this.completingSession = false
			this.reconciledGeneration = identityGeneration
			if (this.active) this.memory.setIdentity(uid, true)
			return { purpose: 'login' }
		} catch (error) {
			const ownedAtFailure = ownsSession()
			if (operation === this.confirmationGeneration)
				this.completingSession = false
			// 同じuidへのログアウト・再ログインは、UIDの一致だけでは判別できない。
			if (ownedAtFailure) {
				const restriction = restrictionFrom(error)
				if (restriction) this.memory.restrict(restriction, uid)
				else if (
					error instanceof RequestError &&
					error.code === 'MAINTENANCE_ACTIVE'
				) {
					await this.memory.logout()
					this.memory.enterMaintenance()
				} else await this.memory.logout()
			} else if (operation === this.confirmationGeneration)
				this.restoreIdentity(this.session.currentUID())
			if (!ownedAtFailure) {
				if (normalOAuthGeneration !== this.normalOAuthGeneration) {
					this.completingSession = false
					if (ownsSignedInIdentity()) {
						await this.memory.logout()
						this.memory.enterMaintenance()
					}
					throw this.normalOAuthError()
				}
				throw new RequestError(401, 'AUTH_REQUIRED')
			}
			if (error instanceof RequestError) throw error
			throw new RequestError(503, 'TEMPORARY_UNAVAILABLE')
		}
	}
}
