import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import available from '../../../../../docs/mypage/fixtures/available.json'
import type { MyPage } from '../contract'
import { MyPageMemory, RequestError } from '../memory'
import type { MonthHistory } from './contract'
import { syntheticMonth } from './fixture'
import { type MonthLoader, MonthMemory } from './memory'

const october = syntheticMonth(
	'2026-10',
	{ 1: [['09:00', '10:00', '読書']] },
	{ asOf: '2026-10-06T03:00:00Z' },
)
const september = syntheticMonth(
	'2026-09',
	{ 3: [['09:00', '10:00', '前の月の作業']] },
	{ currentMonth: '2026-10', asOf: '2026-10-06T03:00:00Z' },
)

async function settle() {
	for (let i = 0; i < 12; i++) await Promise.resolve()
}

// ホームの取得は、手動の更新のたびに新しいgeneratedAtを返す。
function fixture(load: MonthLoader) {
	let second = 0
	const signOut = vi.fn(async () => {})
	const home = new MyPageMemory(async () => {
		const value = structuredClone(available) as MyPage
		value.generatedAt = `2026-10-06T03:00:${String(second++).padStart(2, '0')}Z`
		return value
	}, signOut)
	const spy = vi.fn(load)
	const months = new MonthMemory(spy, home)
	const detach = months.attach()
	return { home, months, load: spy, signOut, detach }
}
const serve: MonthLoader = async (_uid, month) =>
	structuredClone(month === null ? october : september)

describe('private month memory', () => {
	beforeEach(() => {
		vi.useFakeTimers()
	})
	afterEach(() => {
		vi.useRealTimers()
	})

	it('reads this month once after home and again only after a full refresh', async () => {
		const { home, months, load } = fixture(serve)
		expect(load).not.toHaveBeenCalled()
		home.setIdentity('synthetic')
		await settle()
		expect(load).toHaveBeenCalledTimes(1)
		expect(load.mock.calls[0].slice(0, 2)).toEqual(['synthetic', null])
		expect(months.getSnapshot()).toMatchObject({
			month: '2026-10',
			isCurrent: true,
			previous: '2026-09',
			next: null,
			busy: false,
		})
		vi.setSystemTime(Date.parse('2026-10-06T03:00:00Z'))
		// 5分ごとの入室状況の取得では、月の記録を読み直さない。
		home.setVisible(false)
		home.setVisible(true)
		await vi.advanceTimersByTimeAsync(5 * 60_000 + 1000)
		const afterPoll = load.mock.calls.length
		void home.refresh(true)
		await settle()
		expect(load).toHaveBeenCalledTimes(afterPoll + 1)
	})

	it('keeps an opened past month and returns to this month without new reads', async () => {
		const { home, months, load } = fixture(serve)
		home.setIdentity('synthetic')
		await settle()
		months.open('2026-09')
		expect(months.getSnapshot()).toMatchObject({
			month: '2026-09',
			data: null,
			busy: true,
		})
		await settle()
		expect(months.getSnapshot()).toMatchObject({
			month: '2026-09',
			isCurrent: false,
			data: september,
			previous: '2026-08',
			next: '2026-10',
		})
		months.open(months.getSnapshot().next)
		expect(months.getSnapshot()).toMatchObject({
			isCurrent: true,
			data: october,
		})
		months.open('2026-09')
		expect(months.getSnapshot().data).toEqual(september)
		expect(load).toHaveBeenCalledTimes(2)
	})

	it('shows the plan notice only for the refused month and holds none of its data', async () => {
		const { home, months, load } = fixture(async (_uid, month) => {
			if (month !== null) throw new RequestError(403, 'PREMIUM_REQUIRED')
			return structuredClone(october)
		})
		home.setIdentity('synthetic')
		await settle()
		expect(months.getSnapshot().gated).toBe(false)
		months.open('2026-09')
		await settle()
		expect(months.getSnapshot()).toMatchObject({
			month: '2026-09',
			gated: true,
			data: null,
			error: null,
			previous: null,
		})
		months.open(null)
		expect(months.getSnapshot()).toMatchObject({ gated: false, data: october })
		expect(load).toHaveBeenCalledTimes(2)
		expect(home.getSnapshot().phase).toBe('authenticated')
	})

	it.each([
		['logout', (home: MyPageMemory) => void home.logout()],
		['another person', (home: MyPageMemory) => home.setIdentity('other')],
		['pagehide', (home: MyPageMemory) => home.suspend()],
		['maintenance', (home: MyPageMemory) => home.enterMaintenance()],
		[
			'restriction',
			(home: MyPageMemory) => home.restrict('SERVICE_ACCESS_RESTRICTED'),
		],
	])(
		'erases every month on %s and ignores the late response',
		async (_name, leave) => {
			let finish: (value: MonthHistory) => void = () => {}
			const { home, months, load } = fixture((uid, month) =>
				uid === 'synthetic' && month === '2026-09'
					? new Promise((resolve) => {
							finish = resolve
						})
					: uid === 'synthetic'
						? Promise.resolve(structuredClone(october))
						: new Promise(() => {}),
			)
			home.setIdentity('synthetic')
			await settle()
			months.open('2026-09')
			await settle()
			const signal = load.mock.calls[1][2]
			leave(home)
			expect(signal.aborted).toBe(true)
			expect(months.getSnapshot()).toMatchObject({ month: null, data: null })
			finish(structuredClone(september))
			await settle()
			expect(JSON.stringify(months.getSnapshot())).not.toContain('前の月の作業')
			expect(JSON.stringify(months)).not.toContain('前の月の作業')
		},
	)

	it('erases data when the page is left', async () => {
		const { home, months, detach } = fixture(serve)
		home.setIdentity('synthetic')
		await settle()
		detach()
		expect(months.getSnapshot().data).toBeNull()
	})

	it.each([
		['MAINTENANCE_ACTIVE', 503, 'maintenance'],
		['DATA_DELETION_IN_PROGRESS', 403, 'restricted'],
		['PRIVACY_RECONSENT_REQUIRED', 403, 'anonymous'],
		['WEB_ACCOUNT_REQUIRED', 409, 'anonymous'],
	])('moves the whole page for %s', async (code, status, phase) => {
		const { home, months } = fixture(async () => {
			throw new RequestError(status, code)
		})
		home.setIdentity('synthetic')
		await settle()
		expect(home.getSnapshot()).toMatchObject({ phase, data: null })
		expect(months.getSnapshot().data).toBeNull()
	})

	it('renews each rejected token once before giving up', async () => {
		const forced: boolean[][] = []
		const { home, signOut } = fixture(
			async (_uid, _month, _signal, token, app) => {
				forced.push([token, app])
				if (!app) throw new RequestError(403, 'APP_CHECK_REQUIRED')
				throw new RequestError(401, 'AUTH_REQUIRED')
			},
		)
		home.setIdentity('synthetic')
		await settle()
		expect(forced).toEqual([
			[false, false],
			[false, true],
			[true, true],
		])
		expect(signOut).toHaveBeenCalledTimes(1)
	})

	it('returns to this month after a rejected token erased it and a past month failed', async () => {
		let failing = false
		const { home, months } = fixture(async (uid, month, signal, token, app) => {
			if (failing)
				throw token
					? new RequestError(503, 'TEMPORARY_UNAVAILABLE')
					: new RequestError(401, 'AUTH_REQUIRED')
			return serve(uid, month, signal, token, app)
		})
		home.setIdentity('synthetic')
		await settle()
		failing = true
		months.open('2026-09')
		await settle()
		expect(months.getSnapshot()).toMatchObject({
			isCurrent: false,
			data: null,
			error: 'TEMPORARY_UNAVAILABLE',
			next: null,
		})
		failing = false
		months.open(null)
		await settle()
		expect(months.getSnapshot()).toMatchObject({
			isCurrent: true,
			data: october,
			error: null,
			previous: '2026-09',
		})
	})

	it('keeps the last month on a failure and honours Retry-After', async () => {
		let failure: RequestError | null = null
		const { home, months, load } = fixture(async () => {
			if (failure) throw failure
			return structuredClone(october)
		})
		home.setIdentity('synthetic')
		await settle()
		failure = new RequestError(429, 'RATE_LIMITED', 20)
		await vi.advanceTimersByTimeAsync(3000)
		void home.refresh(true)
		await settle()
		expect(months.getSnapshot()).toMatchObject({
			data: october,
			error: 'RATE_LIMITED',
			busy: false,
		})
		const calls = load.mock.calls.length
		months.retry()
		await settle()
		expect(load).toHaveBeenCalledTimes(calls)
		failure = null
		await vi.advanceTimersByTimeAsync(20_000)
		months.retry()
		await settle()
		expect(months.getSnapshot()).toMatchObject({ data: october, error: null })
	})

	it('marks the kept month from a failure until an answer arrives', async () => {
		let fail = false
		const { home, months } = fixture(async (uid, month, ...rest) => {
			if (fail) throw new RequestError(503, 'TEMPORARY_UNAVAILABLE')
			return serve(uid, month, ...rest)
		})
		home.setIdentity('synthetic')
		await settle()
		expect(months.getSnapshot().held).toBe(false)
		fail = true
		months.retry()
		await settle()
		expect(months.getSnapshot()).toMatchObject({ held: true, data: october })
		fail = false
		months.retry()
		expect(months.getSnapshot()).toMatchObject({
			busy: true,
			error: null,
			held: true,
		})
		await settle()
		expect(months.getSnapshot()).toMatchObject({ busy: false, held: false })
	})

	it('does not carry the wait of one account over to another', async () => {
		const { home, months, load } = fixture(async (uid) => {
			if (uid === 'limited') throw new RequestError(429, 'RATE_LIMITED', 600)
			return structuredClone(october)
		})
		home.setIdentity('limited')
		await settle()
		expect(months.getSnapshot().error).toBe('RATE_LIMITED')
		home.setIdentity('other')
		await settle()
		expect(months.getSnapshot()).toMatchObject({ data: october, error: null })
		const calls = load.mock.calls.length
		home.setIdentity('limited')
		await settle()
		expect(months.getSnapshot().error).toBe('RATE_LIMITED')
		expect(load).toHaveBeenCalledTimes(calls)
	})

	it('disappears when the server does not have the feature', async () => {
		const { home, months } = fixture(async () => {
			throw new RequestError(404, 'INVALID_REQUEST')
		})
		home.setIdentity('synthetic')
		await settle()
		expect(months.getSnapshot().missing).toBe(true)
		expect(home.getSnapshot().error).toBeNull()
	})

	it('follows the server into a new month', async () => {
		let newest = october
		const { home, months } = fixture(async () => structuredClone(newest))
		home.setIdentity('synthetic')
		await settle()
		newest = syntheticMonth('2026-11', {}, { asOf: '2026-11-01T03:00:00Z' })
		await vi.advanceTimersByTimeAsync(3000)
		void home.refresh(true)
		await settle()
		expect(months.getSnapshot()).toMatchObject({
			month: '2026-11',
			previous: '2026-10',
			next: null,
		})
	})
})
