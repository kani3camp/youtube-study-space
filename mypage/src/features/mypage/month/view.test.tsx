// @vitest-environment jsdom
import {
	createMemoryHistory,
	createRootRoute,
	createRouter,
	RouterContextProvider,
	RouterProvider,
} from '@tanstack/react-router'
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import home from '../../../../../docs/mypage/fixtures/available.json'
import current from '../../../../../docs/mypage/fixtures/month/current.json'
import { createApp } from '../../../app'
import { ConsentStore, createPrivacy } from '../../../privacy'
import { POLICY_VERSIONS } from '../../../public-policy-config'
import { BrowserRuntime, type BrowserSession } from '../../../runtime'
import type { MonthHistory } from './contract'
import { createMonthFeature } from './feature'
import { syntheticMonth } from './fixture'
import type { MonthMemory, MonthState } from './memory'
import { PAST_MONTH_NOTICE } from './plan-copy'
import { MonthCards, MonthCardsView } from './view'

;(globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true
window.scrollTo = () => {}

let root: Root | null = null
let container: HTMLElement | null = null
async function render(node: React.ReactNode) {
	if (!root) {
		container = document.createElement('div')
		document.body.appendChild(container)
		root = createRoot(container)
	}
	await act(async () => root?.render(node))
}
afterEach(async () => {
	await act(async () => root?.unmount())
	container?.remove()
	root = null
	container = null
	vi.restoreAllMocks()
})

const text = () => container?.textContent ?? ''
const byLabel = (label: string) => {
	const found = container?.querySelector<HTMLElement>(
		`[aria-label^="${label}"]`,
	)
	if (!found) throw new Error(`missing ${label}`)
	return found
}
const click = (target: HTMLElement) => act(async () => target.click())
const press = (key: string) =>
	act(async () => {
		document.activeElement?.dispatchEvent(
			new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }),
		)
	})

function stateOf(
	data: MonthHistory | null,
	overrides: Partial<MonthState> = {},
): MonthState {
	return {
		month: data?.month ?? null,
		isCurrent: true,
		data,
		busy: false,
		error: null,
		gated: false,
		previous: null,
		next: null,
		missing: false,
		...overrides,
	}
}
async function show(
	state: MonthState,
	actions: {
		open?: (month: string | null) => void
		retry?: () => void
		blocked?: string
	} = {},
) {
	const router = createRouter({
		routeTree: createRootRoute(),
		history: createMemoryHistory(),
	})
	await render(
		<RouterContextProvider router={router}>
			<MonthCardsView
				state={state}
				blocked={actions.blocked ?? null}
				open={actions.open ?? (() => {})}
				retry={actions.retry ?? (() => {})}
			/>
		</RouterContextProvider>,
	)
}
const fixture = current as MonthHistory

describe('month calendar', () => {
	it('opens on today with that day’s records and the month totals', async () => {
		await show(stateOf(fixture))
		expect(text()).toContain('2026年10月')
		expect(text()).toContain('合計3時間 15分')
		expect(text()).toContain('来た日5日')
		expect(text()).toContain('日本時間（JST） · 合計は休憩を除く')
		const today = byLabel('10月6日（火・今日）: 1時間')
		expect(today.getAttribute('aria-pressed')).toBe('true')
		expect(today.getAttribute('aria-current')).toBe('date')
		expect(container?.querySelector('.segment')?.textContent).toBe(
			'11:00〜作業名は未設定作業中1時間',
		)
	})

	it('separates came-but-rested, empty, and unavailable days in words', async () => {
		const data = structuredClone(fixture)
		data.days[1] = {
			date: '2026-10-02',
			availability: 'unavailable',
			reasonCode: 'DATA_INCONSISTENT',
			workSec: null,
			segments: [],
		}
		Object.assign(data, {
			availability: 'partial',
			reasonCode: 'DATA_INCONSISTENT',
			total: {
				availability: 'unavailable',
				reasonCode: 'DATA_INCONSISTENT',
				workSec: null,
			},
			activeDays: null,
			workNames: [],
		})
		await show(stateOf(data))
		expect(byLabel('10月5日').getAttribute('aria-label')).toContain(
			'休憩の記録のみ',
		)
		expect(byLabel('10月2日').getAttribute('aria-label')).toContain(
			'取得できません',
		)
		expect(text()).toContain('月の合計などは表示していません')
		expect(text()).toContain('取得できない日')
		expect(text()).not.toContain('来た日')
		expect(text()).not.toContain('作業名ごとの時間')
		await click(byLabel('10月1日'))
		expect(text()).toContain('09:00〜10:00読書1時間')
	})

	it('explains segments that cross midnight on both days', async () => {
		await show(stateOf(fixture))
		await click(byLabel('10月3日'))
		expect(text()).toContain('23:30〜24:00数学翌日へ30分')
		await click(byLabel('10月4日'))
		expect(text()).toContain('00:00〜00:45数学前日から45分')
	})

	it('moves with the keyboard inside the elapsed days and keeps one tab stop', async () => {
		await show(stateOf(fixture))
		const focused = () => document.activeElement?.getAttribute('data-date')
		byLabel('10月6日').focus()
		await press('ArrowRight')
		expect(focused()).toBe('2026-10-06')
		await press('ArrowLeft')
		expect(focused()).toBe('2026-10-05')
		await press('Home')
		expect(focused()).toBe('2026-10-05')
		await press('ArrowUp')
		expect(focused()).toBe('2026-10-05')
		await press('ArrowLeft')
		expect(focused()).toBe('2026-10-04')
		await press('Home')
		expect(focused()).toBe('2026-10-01')
		await press('End')
		expect(focused()).toBe('2026-10-04')
		await press('ArrowDown')
		expect(focused()).toBe('2026-10-04')
		const stops = container?.querySelectorAll('.month-day[tabindex="0"]')
		expect(
			[...(stops ?? [])].map((day) => day.getAttribute('data-date')),
		).toEqual(['2026-10-04'])
		// まだ来ていない日は、記録なしの日と間違えないよう押せない。
		expect(container?.querySelectorAll('.month-future')).toHaveLength(25)
	})

	it('opens a finished month on the last day with a record', async () => {
		const past = syntheticMonth(
			'2026-09',
			{ 3: [['09:00', '10:00', '読書']], 18: [['09:00', '09:30', '読書']] },
			{ currentMonth: '2026-10' },
		)
		await show(stateOf(past, { isCurrent: false }))
		expect(byLabel('9月18日').getAttribute('aria-pressed')).toBe('true')
		expect(text()).not.toContain('今日')
	})

	it('explains the month in which detailed records began', async () => {
		await show(
			stateOf(syntheticMonth('2026-03', {}, { currentMonth: '2026-10' }), {
				isCurrent: false,
			}),
		)
		expect(text()).toContain('2026年3月の途中から')
		expect(text()).toContain('この月の作業の記録はありません')
	})
})

describe('work names', () => {
	it('keeps spellings apart and folds the tail without losing its time', async () => {
		const names = ['math', 'Math', '数学', '', 'long '.repeat(60), 'f', 'g']
		const data = syntheticMonth(
			'2026-10',
			Object.fromEntries(
				names.map((name, index) => [
					index + 1,
					[['09:00', `1${Math.max(0, 6 - index)}:00`, name]],
				]),
			),
			{ asOf: '2026-10-08T03:00:00Z' },
		)
		await show(stateOf(data))
		const rows = () =>
			[...(container?.querySelectorAll('.names-list li') ?? [])].map(
				(item) => item.textContent,
			)
		expect(rows()).toHaveLength(6)
		expect(rows().slice(0, 2)).toEqual(['math7時間', 'Math6時間'])
		expect(rows()[3]).toBe('作業名は未設定4時間')
		expect(rows()[4]).toContain('long '.repeat(60))
		expect(rows()[5]).toBe('そのほか（2件）3時間')
		const toggle = container?.querySelector<HTMLElement>('.names-toggle')
		if (!toggle) throw new Error('missing toggle')
		await click(toggle)
		expect(rows()).toHaveLength(7)
		expect(toggle.getAttribute('aria-expanded')).toBe('true')
	})
})

describe('month navigation and failures', () => {
	it('asks to try again after going offline instead of promising an automatic update', async () => {
		vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
		const memory = {
			subscribe: () => () => {},
			getSnapshot: () => failed,
			retryWait: 0,
		} as unknown as MonthMemory
		const failed = stateOf(null, { error: 'TEMPORARY_UNAVAILABLE' })
		await render(<MonthCards memory={memory} />)
		expect(container?.querySelector('[role="alert"]')?.textContent).toBe(
			'オフラインです。通信が戻ってから、もう一度お試しください。',
		)
		expect(text()).not.toContain('自動で更新')
	})

	it('shows nothing once the server answers that it has no month feature', async () => {
		await show(stateOf(null, { busy: true }))
		expect(text()).toContain('読み込んでいます')
		await show(stateOf(null, { missing: true, error: 'INVALID_REQUEST' }))
		expect(container?.innerHTML).toBe('')
	})

	it('shows the draft notice only in the refused month, without a price or a date', async () => {
		const open = vi.fn()
		await show(stateOf(fixture, { previous: '2026-09' }), { open })
		expect(text()).not.toContain(PAST_MONTH_NOTICE.title)
		expect(text()).not.toMatch(/有料|Premium|プレミアム/)
		await click(byLabel('前の月'))
		expect(open).toHaveBeenCalledWith('2026-09')
		await show(
			stateOf(null, {
				month: '2026-09',
				isCurrent: false,
				gated: true,
				next: '2026-10',
			}),
			{ open },
		)
		expect(text()).toContain(PAST_MONTH_NOTICE.title)
		expect(text()).toContain('（仮）')
		expect(PAST_MONTH_NOTICE.title + PAST_MONTH_NOTICE.body).not.toMatch(
			/\d|円|無料/,
		)
		expect(container?.querySelector('.month-calendar, .names-card')).toBeNull()
		open.mockClear()
		await click(byLabel('前の月'))
		expect(open).not.toHaveBeenCalled()
		await click(byLabel('次の月'))
		expect(open).toHaveBeenCalledWith('2026-10')
	})

	it('keeps the old month but stops calling it today when a refresh failed', async () => {
		const retry = vi.fn()
		await show(stateOf(fixture, { error: 'TEMPORARY_UNAVAILABLE' }), { retry })
		expect(text()).toContain('更新できませんでした')
		expect(text()).not.toContain('今日')
		const button = [...(container?.querySelectorAll('button') ?? [])].find(
			(item) => item.textContent === '再試行',
		)
		if (!button) throw new Error('missing retry')
		await click(button)
		expect(retry).toHaveBeenCalledTimes(1)
	})

	it('does not present a first failure as an empty month', async () => {
		await show(stateOf(null, { error: 'TEMPORARY_UNAVAILABLE' }))
		expect(text()).toContain('月の記録を取得できませんでした')
		expect(text()).not.toMatch(/0分|記録なし/)
		expect(text()).not.toContain('今月に戻る')
	})

	it.each([
		['without data', null],
		['with older data', fixture],
	])(
		'always offers the way back when a past month failed %s',
		async (_name, data) => {
			const open = vi.fn()
			await show(
				stateOf(data, {
					month: '2026-09',
					isCurrent: false,
					error: 'TEMPORARY_UNAVAILABLE',
					previous: null,
					next: null,
				}),
				{ open },
			)
			const back = [...(container?.querySelectorAll('button') ?? [])].find(
				(item) => item.textContent === '今月に戻る',
			)
			if (!back) throw new Error('missing way back')
			await click(back)
			expect(open).toHaveBeenCalledWith(null)
		},
	)
})

describe('feature switch', () => {
	async function openHome(monthlyHistory: boolean) {
		const paths: string[] = []
		const request = vi.fn(async (input: RequestInfo | URL) => {
			const path = String(input)
			paths.push(path)
			if (path === '/api/public/mypage-status')
				return Response.json({ maintenanceEnabled: false })
			if (path === '/api/auth/session/complete')
				return new Response(null, { status: 204 })
			if (path === '/api/mypage/month') return Response.json(current)
			if (path.startsWith('/api/mypage')) return Response.json(home)
			throw new Error(`unexpected ${path}`)
		})
		const session: BrowserSession = {
			currentUID: () => 'synthetic',
			idToken: async () => 'synthetic-id',
			appCheck: async () => 'synthetic-app',
			subscribe: (listener) => {
				listener('synthetic')
				return () => {}
			},
			recheck: async () => 'synthetic',
			signIn: async () => 'synthetic',
			signOut: async () => {},
		}
		const runtime = new BrowserRuntime(
			session,
			{ ...POLICY_VERSIONS },
			request as typeof fetch,
			null,
			monthlyHistory ? createMonthFeature : null,
		)
		const values = new Map<string, string>()
		const router = createApp(
			runtime,
			createMemoryHistory({ initialEntries: ['/mypage'] }),
			createPrivacy(
				new ConsentStore({
					getItem: (key) => values.get(key) ?? null,
					setItem: (key, value) => void values.set(key, value),
					removeItem: (key) => void values.delete(key),
				}),
				{ start: () => {}, stop: () => {}, send: () => {} },
			),
		)
		await render(<RouterProvider router={router} />)
		for (let i = 0; i < 30; i++)
			await act(async () => {
				await Promise.resolve()
			})
		const grid = container?.querySelector('.mypage-grid')
		if (!grid) throw new Error(`home not shown: ${text()}`)
		return { paths, grid }
	}

	it('makes no request and leaves the page exactly as it was when off', async () => {
		const off = await openHome(false)
		expect(off.paths.some((path) => path.includes('month'))).toBe(false)
		const before = container?.innerHTML
		await act(async () => root?.unmount())
		container?.remove()
		root = null

		const on = await openHome(true)
		expect(
			on.paths.filter((path) => path === '/api/mypage/month'),
		).toHaveLength(1)
		const added = on.grid.querySelectorAll('.month-card, .names-card')
		expect(added).toHaveLength(2)
		for (const card of added) card.remove()
		// 足したカードを除けば、有効にしたときも既存の画面は変わらない。
		expect(container?.innerHTML).toBe(before)
	})
})
