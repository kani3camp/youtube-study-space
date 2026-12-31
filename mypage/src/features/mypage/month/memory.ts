import { authorizedGet, type TokenSource } from '../client'
import { type MyPageMemory, RequestError } from '../memory'
import { type MonthHistory, parseMonth, shiftMonth } from './contract'

export type MonthLoader = (
	uid: string,
	month: string | null,
	signal: AbortSignal,
	forceToken: boolean,
	forceAppCheck: boolean,
) => Promise<MonthHistory>

export function createMonthLoader(
	tokens: TokenSource,
	request: typeof fetch = fetch,
): MonthLoader {
	return async (uid, month, signal, forceToken, forceAppCheck) =>
		parseMonth(
			await authorizedGet(
				tokens,
				request,
				month === null
					? '/api/mypage/month'
					: `/api/mypage/month?month=${month}`,
				uid,
				signal,
				forceToken,
				forceAppCheck,
			),
			month,
		)
}

export type MonthState = {
	// 表示する月（YYYY-MM）。今月をまだ一度も取得していなければnull。
	month: string | null
	isCurrent: boolean
	data: MonthHistory | null
	busy: boolean
	error: string | null
	// 今月の更新に失敗し、前に取得した記録を残している。取り直しの応答が届くまで外さない。
	held: boolean
	// サーバーが、この月を見せないと答えた。
	gated: boolean
	previous: string | null
	next: string | null
	// サーバーに月の記録の機能がない。
	missing: boolean
}

const EMPTY: MonthState = {
	month: null,
	isCurrent: true,
	data: null,
	busy: false,
	error: null,
	held: false,
	gated: false,
	previous: null,
	next: null,
	missing: false,
}

// 月の記録。ホームの記録と同じく個人データなのでメモリだけに置き、
// ホーム側の世代が変わったとき（ログアウト・本人の切替・制限・メンテナンス・pagehide）に必ず消す。
export class MonthMemory {
	private state = EMPTY
	private listeners = new Set<() => void>()
	private current: MonthHistory | null = null
	private past = new Map<string, MonthHistory>()
	private gated = new Set<string>()
	// 表示中の過去の月。nullは今月で、月が替わればサーバーの今月に付いていく。
	private selected: string | null = null
	private missing = false
	private paused = false
	private busy = false
	private error: string | null = null
	private held = false
	private generation = -1
	private homeGeneratedAt: string | null = null
	private currentOutdated = true
	private controller: AbortController | null = null
	private retryAt = Number.NEGATIVE_INFINITY
	private retryUID: string | null = null

	private load: MonthLoader
	private home: MyPageMemory
	constructor(load: MonthLoader, home: MyPageMemory) {
		this.load = load
		this.home = home
	}

	getSnapshot = () => this.state
	subscribe = (listener: () => void) => {
		this.listeners.add(listener)
		return () => this.listeners.delete(listener)
	}
	// 429の待機の残り（ミリ秒）。サーバーの制限はアカウントごとなので、別のアカウントには引き継がない。
	get retryWait() {
		return this.home.identity === this.retryUID
			? this.retryAt - performance.now()
			: 0
	}

	// ホームの記録と生存期間をそろえる。
	attach() {
		const detach = this.home.subscribe(this.sync)
		this.sync()
		return () => {
			detach()
			this.reset()
		}
	}

	private publish() {
		const data =
			this.selected === null
				? this.current
				: (this.past.get(this.selected) ?? null)
		const month = this.selected ?? this.current?.month ?? null
		const gated = this.selected !== null && this.gated.has(this.selected)
		const newest = this.current?.currentMonth ?? null
		const first = this.current?.firstMonth ?? null
		this.state = {
			month,
			isCurrent: this.selected === null,
			data,
			busy: this.busy,
			error: this.error,
			held: this.held && this.selected === null,
			gated,
			previous:
				month !== null && first !== null && month > first && !gated
					? shiftMonth(month, -1)
					: null,
			next:
				this.selected !== null && newest !== null && this.selected < newest
					? shiftMonth(this.selected, 1)
					: null,
			missing: this.missing,
		}
		for (const listener of this.listeners) listener()
	}

	private stop() {
		this.controller?.abort()
		this.controller = null
		this.busy = false
	}

	private reset() {
		this.stop()
		this.current = null
		this.past.clear()
		this.gated.clear()
		this.selected = null
		this.missing = false
		this.paused = false
		this.error = null
		this.held = false
		this.homeGeneratedAt = null
		this.currentOutdated = true
		if (this.state !== EMPTY) {
			this.state = EMPTY
			for (const listener of this.listeners) listener()
		}
	}

	private sync = () => {
		const { phase, data } = this.home.getSnapshot()
		if (this.paused && data !== null) return
		if (this.home.generation !== this.generation || data === null) {
			this.generation = this.home.generation
			this.reset()
		}
		// generatedAtが進むのは全項目を取得したときだけ。5分ごとの入室状況の取得では読み直さない。
		if (
			phase !== 'authenticated' ||
			data === null ||
			data.generatedAt === this.homeGeneratedAt
		)
			return
		this.homeGeneratedAt = data.generatedAt
		this.currentOutdated = true
		this.gated.clear()
		// 終わった月の記録は増えないため、取得済みなら読み直さない。
		if (this.selected === null || !this.past.has(this.selected))
			void this.fetch()
	}

	// 今月より前の月、または今月（null）を開く。
	open(month: string | null) {
		const newest = this.current?.currentMonth
		this.stop()
		this.error = null
		this.selected = month === null || month === newest ? null : month
		const ready =
			this.selected === null
				? this.current !== null && !this.currentOutdated
				: this.past.has(this.selected) || this.gated.has(this.selected)
		if (ready) this.publish()
		else void this.fetch()
	}

	// 連携の解除を待つ間は、ホームの通知があっても取得しない。ログアウトや本人の切替では自動で戻る。
	pause() {
		this.paused = true
		this.stop()
	}

	// 止めている間に捨てた取得は、ログインを続けている場合だけやり直す。
	resume() {
		this.paused = false
		this.sync()
	}

	retry() {
		void this.fetch()
	}

	private async fetch() {
		const uid = this.home.identity
		if (uid === null) return
		this.stop()
		if (this.retryWait > 0) {
			this.error = 'RATE_LIMITED'
			if (this.selected === null) this.held = true
			this.publish()
			return
		}
		const target = this.selected
		const controller = new AbortController()
		this.controller = controller
		const owns = () =>
			this.controller === controller && this.home.generation === this.generation
		this.busy = true
		this.error = null
		this.publish()
		try {
			let forceToken = false
			let forceAppCheck = false
			for (;;) {
				try {
					const data = await this.load(
						uid,
						target,
						controller.signal,
						forceToken,
						forceAppCheck,
					)
					if (!owns()) return
					this.missing = false
					if (target === null) {
						this.current = data
						this.currentOutdated = false
						this.held = false
					} else this.past.set(target, data)
					return
				} catch (error) {
					if (!owns()) return
					if (
						error instanceof RequestError &&
						error.status === 401 &&
						!forceToken
					) {
						// 本人を確かめ直す前に、表示中の記録を消す。
						this.current = null
						this.past.clear()
						this.publish()
						forceToken = true
					} else if (
						error instanceof RequestError &&
						error.code === 'APP_CHECK_REQUIRED' &&
						!forceAppCheck
					)
						forceAppCheck = true
					else throw error
				}
			}
		} catch (error) {
			if (!owns() || this.home.rejectAccess(error)) return
			const failure =
				error instanceof RequestError
					? error
					: new RequestError(503, 'TEMPORARY_UNAVAILABLE')
			if (failure.code === 'PREMIUM_REQUIRED' && target !== null) {
				this.past.delete(target)
				this.gated.add(target)
				return
			}
			this.missing = failure.status === 404
			this.error = failure.code
			if (target === null) this.held = true
			if (failure.status === 429) {
				this.retryUID = uid
				this.retryAt =
					performance.now() + Math.max(1, failure.retryAfter) * 1000
			}
		} finally {
			if (owns()) {
				this.controller = null
				this.busy = false
				this.publish()
			}
		}
	}
}
