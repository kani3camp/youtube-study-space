import type {
	Account,
	Current,
	Metric,
	MyPage,
	ReasonCode,
	Section,
} from './contract'

export type Retained<T> = {
	data: T | null
	asOf: string | null
	stale: boolean
	reason: ReasonCode | null
}
export type ViewData = {
	current: Retained<Current>
	account: Retained<Account>
	summary: Record<'today' | 'week' | 'lifetime', Retained<number>>
	recent: (Retained<number> & { date: string })[]
	generatedAt: string
}
export type MemoryState = {
	phase:
		| 'bootstrapping'
		| 'anonymous'
		| 'authenticated'
		| 'signing-out'
		| 'restricted'
		| 'maintenance'
	data: ViewData | null
	busy: boolean
	error: string | null
	// 更新に失敗し、前に取得した値を残している。取り直しの応答が届くまで外さない。
	held: boolean
	receivedAt: number | null
}

export class RequestError extends Error {
	readonly status: number
	readonly code: string
	readonly retryAfter: number
	constructor(status: number, code: string, retryAfter = 0) {
		super('MyPage request failed')
		this.status = status
		this.code = code
		this.retryAfter = retryAfter
	}
}

export type RestrictionCode =
	'SERVICE_ACCESS_RESTRICTED' | 'DATA_DELETION_IN_PROGRESS'

export function restrictionFrom(error: unknown): RestrictionCode | null {
	return error instanceof RequestError &&
		error.status === 403 &&
		(error.code === 'SERVICE_ACCESS_RESTRICTED' ||
			error.code === 'DATA_DELETION_IN_PROGRESS')
		? error.code
		: null
}

// 通信の失敗や混雑など、時間を置けば回復しうる失敗。認証の失効や利用制限は含めない。
// APP_CHECK_REQUIREDは、通信できずにApp Checkのトークンを取れない場合も含む。
export function isTemporaryFailure(error: unknown): error is RequestError {
	return (
		error instanceof RequestError &&
		(error.status >= 500 ||
			error.status === 429 ||
			error.code === 'APP_CHECK_REQUIRED')
	)
}

export type Loader = (
	uid: string,
	signal: AbortSignal,
	forceToken: boolean,
	forceAppCheck: boolean,
	currentOnly?: boolean,
) => Promise<MyPage>

const jstDay = new Intl.DateTimeFormat('sv-SE', {
	timeZone: 'Asia/Tokyo',
	year: 'numeric',
	month: '2-digit',
	day: '2-digit',
})

// JSTの日付（YYYY-MM-DD）。表示側と取得判定で同じ境界を使う。
export function jstDate(value: string | number | Date) {
	return jstDay.format(new Date(value))
}

// 応答の時点で、日付依存の集計がすべて取得できているか（保持値での代替を含まない）。
function dayDataObtained(response: MyPage) {
	const summary = response.summary.data
	const recent = response.recent7Days.data
	return (
		summary !== null &&
		[summary.today, summary.week, summary.lifetime].every(
			(metric) => metric.availability === 'available',
		) &&
		recent.length > 0 &&
		recent.every((metric) => metric.availability === 'available')
	)
}

function retain<T>(
	previous: Retained<T> | undefined,
	section: Section<T>,
	asOf: string,
): Retained<T> {
	if (section.data !== null)
		return {
			data: section.data,
			asOf,
			stale: section.availability !== 'available',
			reason: section.reasonCode,
		}
	return {
		data: previous?.data ?? null,
		asOf: previous?.asOf ?? null,
		stale: true,
		reason: section.reasonCode,
	}
}

function retainMetric(
	previous: Retained<number> | undefined,
	metric: Metric | undefined,
	asOf: string,
): Retained<number> {
	if (metric?.availability === 'available')
		return { data: metric.workSec, asOf, stale: false, reason: null }
	return {
		data: previous?.data ?? null,
		asOf: previous?.asOf ?? null,
		stale: true,
		reason: metric?.reasonCode ?? 'SOURCE_UNAVAILABLE',
	}
}

export function mergeResponse(
	previous: ViewData | null,
	next: MyPage,
): ViewData {
	return {
		current: retain(previous?.current, next.current, next.generatedAt),
		account: retain(
			next.account.reasonCode === 'METADATA_TOO_OLD'
				? undefined
				: previous?.account,
			next.account,
			next.generatedAt,
		),
		summary: {
			today: retainMetric(
				previous?.summary.today,
				next.summary.data?.today,
				next.generatedAt,
			),
			week: retainMetric(
				previous?.summary.week,
				next.summary.data?.week,
				next.generatedAt,
			),
			lifetime: retainMetric(
				previous?.summary.lifetime,
				next.summary.data?.lifetime,
				next.generatedAt,
			),
		},
		recent: next.recent7Days.data.map((day) => ({
			date: day.date,
			...retainMetric(
				previous?.recent.find((item) => item.date === day.date),
				day,
				next.generatedAt,
			),
		})),
		generatedAt: next.generatedAt,
	}
}

// 個人データはこのインスタンス内だけに置く。世代を変更することで、
// fetch実装がAbortSignalを無視しても遅延レスポンスを無効にする。
// 初回取得や手動更新を遅らせず、定期更新の費用を抑える。
const VISIBLE_POLL_INTERVAL_MS = 5 * 60_000
// 集計が欠けたときに全項目を取り直す間隔の上限。
const DAY_DATA_RETRY_MAX_MS = 60 * 60_000

// 保存済みのログインを一時的に確認できないときの、画面用のエラーコード。
export const SESSION_UNCONFIRMED = 'SESSION_UNCONFIRMED'

// 本人の操作で連携を解除し終えたことを、ログイン画面で案内するためのコード。
export const LINK_REMOVED = 'LINK_REMOVED'

export class MyPageMemory {
	private state: MemoryState = {
		phase: 'bootstrapping',
		data: null,
		busy: false,
		error: null,
		held: false,
		receivedAt: null,
	}
	private uid: string | null = null
	private epoch = 0
	private listeners = new Set<() => void>()
	private controller: AbortController | null = null
	private timer: ReturnType<typeof setTimeout> | null = null
	private visible = true
	private routeActive = true
	private online = true
	private failures = 0
	// 日付依存の集計（summary・recent）を同期済みとみなすJST日付。
	private syncedDate: string | null = null
	// 集計が欠けた全項目取得の記録。dateは取得を始めた時点のブラウザ時計のJST日付。
	private dayDataMiss: {
		date: string
		count: number
		retryAt: number
		retryMonoAt: number
	} | null = null
	private pendingManual = false
	private ignoreAuthUntilSignedOut = false
	private lastManual = Number.NEGATIVE_INFINITY
	private retryAt = 0
	// retryAtと同じ待機を、端末の時計に左右されないperformance.now()基準で持つ。
	private retryMonoAt = 0
	private automaticRetryAt = 0
	// automaticRetryAtと同じ待機を、performance.now()基準で持つ。
	private automaticRetryMonoAt = 0
	private retryUID: string | null = null

	private load: Loader
	private signOut: () => Promise<void>
	private now: () => number
	private onMaintenance: () => void
	constructor(
		load: Loader,
		signOut: () => Promise<void>,
		now = Date.now,
		onMaintenance: () => void = () => {},
	) {
		this.load = load
		this.signOut = signOut
		this.now = now
		this.onMaintenance = onMaintenance
	}

	getSnapshot = () => this.state
	// 429の待機期限（エポックミリ秒）。この時刻までは手動更新も受け付けない。待機がなければ過去の値。
	get manualRetryWait() {
		return this.rateWaitRemaining()
	}
	// 429の待機の残り（ミリ秒）。端末の時計を戻されても、待機の長さ以上は待たせない。
	// 時計を進められた場合は、壁時計の側が先に尽きる。
	private rateWaitRemaining() {
		return this.waitRemaining(this.retryAt, this.retryMonoAt)
	}
	private waitRemaining(at: number, monoAt: number) {
		return Math.min(at - this.now(), monoAt - performance.now())
	}
	get generation() {
		return this.epoch
	}
	// 記録を取得してよい本人。ログイン済みの画面以外ではnull。
	get identity() {
		return this.state.phase === 'authenticated' ? this.uid : null
	}
	subscribe = (listener: () => void) => {
		this.listeners.add(listener)
		return () => this.listeners.delete(listener)
	}

	private publish(state: MemoryState) {
		this.state = state
		for (const listener of this.listeners) listener()
	}
	private stop() {
		if (this.timer !== null) clearTimeout(this.timer)
		this.timer = null
		this.controller?.abort()
		this.controller = null
	}
	private clear(phase: MemoryState['phase'], error: string | null = null) {
		this.epoch++
		this.pendingManual = false
		this.syncedDate = null
		this.dayDataMiss = null
		this.stop()
		this.publish({
			phase,
			data: null,
			busy: false,
			error,
			held: false,
			receivedAt: null,
		})
	}

	setIdentity(uid: string | null, freshLogin = false) {
		if (this.ignoreAuthUntilSignedOut && uid !== null) return
		if (uid === null) this.ignoreAuthUntilSignedOut = false
		if (
			uid === this.uid &&
			this.state.phase !== 'bootstrapping' &&
			!(freshLogin && this.state.phase === 'restricted')
		)
			return
		if (uid !== null && uid !== this.retryUID) {
			this.retryUID = uid
			this.failures = 0
			this.retryAt = 0
			this.retryMonoAt = 0
			this.automaticRetryAt = 0
			this.lastManual = Number.NEGATIVE_INFINITY
		}
		this.uid = uid
		this.clear(uid === null ? 'anonymous' : 'authenticated')
		if (uid !== null) void this.refresh()
	}

	isRestricted(uid: string | null) {
		return this.state.phase === 'restricted' && uid === this.uid
	}

	// 確定した拒否は、新たにログインするまで同じ本人に対して維持する。
	// 消去時は通知前に世代を進め、遅延レスポンスを拒否する。
	restrict(code: RestrictionCode, uid = this.uid) {
		this.uid = uid
		this.clear('restricted', code)
	}

	enterMaintenance(error = 'MAINTENANCE_ACTIVE') {
		if (this.state.phase === 'maintenance' && this.state.error === error) return
		this.clear('maintenance', error)
		if (error === 'MAINTENANCE_ACTIVE') this.onMaintenance()
	}

	resumeAfterMaintenance() {
		if (this.state.phase !== 'maintenance') return
		this.clear(this.uid === null ? 'anonymous' : 'authenticated')
		if (this.uid !== null) void this.refresh()
	}

	// 進行中の取得を取り消す。取り消した取得の結果は、届いても反映しない。
	cancelRefresh() {
		this.epoch++
		this.pendingManual = false
		this.stop()
		if (this.state.busy) this.publish({ ...this.state, busy: false })
	}

	setVisible(visible: boolean) {
		if (visible === this.visible) return
		this.visible = visible
		this.resumeFetching()
	}

	setRouteActive(active: boolean) {
		if (active === this.routeActive) return
		this.routeActive = active
		this.resumeFetching()
	}

	setOnline(online: boolean) {
		if (online === this.online) return
		this.online = online
		this.resumeFetching()
	}

	private canFetch() {
		return this.visible && this.routeActive && this.online
	}

	private resumeFetching() {
		if (!this.canFetch()) {
			if (this.timer !== null) clearTimeout(this.timer)
			this.timer = null
		} else {
			// 短いタブ切替で、費用の大きい同じ履歴読み取りを再開しない。
			// エラー時は既存の待機時間とRetry-Afterの規則に従って再試行する。
			const elapsed =
				this.state.receivedAt === null
					? Number.POSITIVE_INFINITY
					: this.now() - this.state.receivedAt
			if (
				this.state.error === null &&
				elapsed >= 0 &&
				elapsed < VISIBLE_POLL_INTERVAL_MS
			)
				this.schedule(VISIBLE_POLL_INTERVAL_MS - elapsed)
			else void this.refresh(false, true)
		}
	}

	// pagehideでは、bfcacheの保存前に画面表示とキャッシュ内の個人データを消去する。
	suspend(freshLogin = false) {
		if (this.state.phase === 'restricted' && !freshLogin) {
			this.clear('restricted', this.state.error)
			return
		}
		this.uid = null
		this.clear('bootstrapping')
	}

	// 保存済みのログインを一時的に確認できない間の状態。本人を確定せず、個人データも持たない。
	holdSession() {
		this.uid = null
		this.clear('bootstrapping', SESSION_UNCONFIRMED)
	}

	get holdingSession() {
		return (
			this.state.phase === 'bootstrapping' &&
			this.state.error === SESSION_UNCONFIRMED
		)
	}

	markSessionChecking() {
		if (this.holdingSession) this.publish({ ...this.state, busy: true })
	}

	// reason は、ログアウト後のログイン画面で理由を案内するためのエラーコード。
	async logout(reason?: string) {
		this.ignoreAuthUntilSignedOut = true
		this.uid = null
		this.clear('signing-out')
		const epoch = this.epoch
		try {
			await this.signOut()
			if (epoch !== this.epoch) return
			this.ignoreAuthUntilSignedOut = false
			this.publish({
				...this.state,
				phase: 'anonymous',
				...(reason ? { error: reason } : {}),
			})
		} catch {
			if (epoch !== this.epoch) return
			this.publish({
				...this.state,
				phase: 'anonymous',
				error: 'LOGOUT_FAILED',
			})
		}
	}

	// 本人の記録を見せられなくなった失敗なら、画面の状態を切り替えてtrueを返す。
	rejectAccess(error: unknown): boolean {
		if (error instanceof RequestError && error.code === 'MAINTENANCE_ACTIVE') {
			this.enterMaintenance()
			return true
		}
		const restriction = restrictionFrom(error)
		if (restriction) {
			this.restrict(restriction)
			return true
		}
		if (
			error instanceof RequestError &&
			(error.status === 401 ||
				error.code === 'PRIVACY_RECONSENT_REQUIRED' ||
				error.code === 'WEB_ACCOUNT_REQUIRED')
		) {
			void this.logout(error.code)
			return true
		}
		return false
	}

	private schedule(delay: number) {
		if (
			!this.canFetch() ||
			this.uid === null ||
			this.state.phase === 'restricted' ||
			this.state.phase === 'maintenance'
		)
			return
		if (this.timer !== null) clearTimeout(this.timer)
		this.timer = setTimeout(
			() => {
				this.timer = null
				void this.refresh(this.pendingManual, true)
			},
			Math.max(delay, this.rateWaitRemaining()),
		)
	}

	// 取り直しの間隔は、5分・5分・10分・20分・40分、以後60分。日付が変われば数え直す。
	private recordDayDataMiss(date: string) {
		const count =
			this.dayDataMiss?.date === date ? this.dayDataMiss.count + 1 : 1
		// 定期取得のタイマーがわずかに早く動いても、その回で取り直せるようにする。
		const wait =
			Math.min(
				DAY_DATA_RETRY_MAX_MS,
				VISIBLE_POLL_INTERVAL_MS * 2 ** Math.max(0, count - 2),
			) -
			VISIBLE_POLL_INTERVAL_MS / 2
		this.dayDataMiss = {
			date,
			count,
			retryAt: this.now() + wait,
			retryMonoAt: performance.now() + wait,
		}
	}

	async refresh(manual = false, periodic = false) {
		if (
			!this.canFetch() ||
			this.uid === null ||
			this.state.phase === 'restricted' ||
			this.state.phase === 'maintenance'
		)
			return
		// 明示的な手動再試行は通常の通信待機を省略できる。
		// 表示・ルート・ネットワークのイベントでは、その絶対期限を維持する。
		if (this.state.busy) {
			if (manual) this.pendingManual = true
			return
		}
		const remaining = Math.max(
			this.rateWaitRemaining(),
			manual
				? Number.NEGATIVE_INFINITY
				: this.waitRemaining(this.automaticRetryAt, this.automaticRetryMonoAt),
		)
		if (remaining > 0) {
			this.schedule(remaining)
			return
		}
		// 端末の時計が戻ると差が負になる。そのときは連打とみなさず、更新を受け付ける。
		const sinceManual = this.now() - this.lastManual
		if (manual && sinceManual >= 0 && sinceManual < 2000) return
		if (manual) this.lastManual = this.now()
		this.pendingManual = false
		// 定期取得は、集計が現在のJST日付で同期済みの場合と、欠けた集計を取り直す時刻の前に
		// currentOnlyにする。取り直しは定期取得に相乗りさせ、通信の回数を増やさない。
		// 定期取得の判定には取得開始時点のthis.now()のJST日付を使う。
		const requestDate = jstDate(this.now())
		let currentOnly =
			periodic &&
			!manual &&
			this.state.data !== null &&
			(this.syncedDate === requestDate ||
				(this.dayDataMiss?.date === requestDate &&
					this.waitRemaining(
						this.dayDataMiss.retryAt,
						this.dayDataMiss.retryMonoAt,
					) > 0))
		if (this.timer !== null) clearTimeout(this.timer)
		this.timer = null
		const uid = this.uid
		const epoch = this.epoch
		const controller = new AbortController()
		this.controller = controller
		this.publish({ ...this.state, busy: true, error: null })
		let delay = VISIBLE_POLL_INTERVAL_MS
		try {
			let forceToken = false
			let forceAppCheck = false
			let response: MyPage
			for (;;) {
				if (!this.canFetch()) return
				try {
					response = await this.load(
						uid,
						controller.signal,
						forceToken,
						forceAppCheck,
						currentOnly,
					)
					break
				} catch (error) {
					if (epoch !== this.epoch) return
					if (
						error instanceof RequestError &&
						error.status === 401 &&
						!forceToken
					) {
						// トークンを強制更新する前に値を消去する。
						this.publish({
							...this.state,
							data: null,
							held: false,
							receivedAt: null,
						})
						currentOnly = false
						forceToken = true
						continue
					}
					if (
						error instanceof RequestError &&
						error.code === 'APP_CHECK_REQUIRED' &&
						!forceAppCheck
					) {
						forceAppCheck = true
						continue
					}
					throw error
				}
			}
			if (epoch !== this.epoch || uid !== this.uid) return
			if (!currentOnly) {
				// 応答で集計がすべて取得できた場合だけ同期済みにする。欠けがあれば、
				// 初回・手動・定期のどれでも、間隔を空けて全項目を取り直す。
				// 保存する日付は応答のgeneratedAt（サーバー時刻）のJST日付にする。
				// クライアント時計が進んでいて応答がまだ前日なら、次回も全項目取得になる。
				// NOTE: 時計が日単位でずれたブラウザは一致せず、5分ごとの定期取得が毎回
				// 全項目取得になる。回数は定期取得1回につき1回に限られ、時計が正しければ解消する。
				if (dayDataObtained(response)) {
					this.dayDataMiss = null
					if (Number.isFinite(Date.parse(response.generatedAt)))
						this.syncedDate = jstDate(response.generatedAt)
				} else {
					this.syncedDate = null
					this.recordDayDataMiss(requestDate)
				}
			}
			this.failures = 0
			this.automaticRetryAt = 0
			this.publish({
				...this.state,
				data:
					currentOnly && this.state.data
						? {
								...this.state.data,
								current: retain(
									this.state.data.current,
									response.current,
									response.generatedAt,
								),
								account: retain(
									response.account.reasonCode === 'METADATA_TOO_OLD'
										? undefined
										: this.state.data.account,
									response.account,
									response.generatedAt,
								),
							}
						: mergeResponse(this.state.data, response),
				held: false,
				receivedAt: this.now(),
			})
		} catch (error) {
			if (epoch !== this.epoch) return
			if (this.rejectAccess(error)) return
			if (this.state.data) {
				const data = this.state.data
				const stale = <T>(value: Retained<T>) => ({
					...value,
					stale: value.data !== null,
				})
				this.publish({
					...this.state,
					data: {
						...data,
						current: stale(data.current),
						...(currentOnly
							? {}
							: {
									summary: {
										today: stale(data.summary.today),
										week: stale(data.summary.week),
										lifetime: stale(data.summary.lifetime),
									},
									recent: data.recent.map((item) => ({
										...item,
										...stale(item),
									})),
								}),
					},
				})
			}
			this.failures++
			delay = Math.min(300_000, 60_000 * 2 ** Math.min(this.failures - 1, 3))
			if (
				error instanceof RequestError &&
				error.status === 429 &&
				Number.isFinite(error.retryAfter)
			) {
				const cooldown = Math.min(3600, Math.max(0, error.retryAfter)) * 1000
				this.retryAt = Math.max(this.retryAt, this.now() + cooldown)
				this.retryMonoAt = Math.max(
					this.retryMonoAt,
					performance.now() + cooldown,
				)
				delay = Math.max(delay, cooldown)
			}
			this.automaticRetryAt = this.now() + delay
			this.automaticRetryMonoAt = performance.now() + delay
			this.publish({
				...this.state,
				held: this.state.data !== null,
				error:
					error instanceof RequestError ? error.code : 'TEMPORARY_UNAVAILABLE',
			})
		} finally {
			if (epoch === this.epoch) {
				this.controller = null
				this.publish({ ...this.state, busy: false })
				if (this.pendingManual) void this.refresh(true)
				else this.schedule(delay)
			}
		}
	}

	dispose() {
		this.uid = null
		this.clear('anonymous')
		this.listeners.clear()
	}
}
