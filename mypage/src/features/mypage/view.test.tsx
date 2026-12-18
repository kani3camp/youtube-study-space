import {
	createMemoryHistory,
	createRootRoute,
	createRouter,
	RouterContextProvider,
} from '@tanstack/react-router'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import fixture from '../../../../docs/mypage/fixtures/available.json'
import { youtubeChannelURLsForProject } from '../../youtube-channel'
import type { MyPage } from './contract'
import { type MemoryState, mergeResponse } from './memory'
import { MyPageView } from './view'

function markup(state: MemoryState, liveURL: string | null = null) {
	// MyPageView の内部遷移は TanStack Router の Link を使うため、
	// 静的描画でもルーターの文脈だけ用意する。
	const router = createRouter({
		routeTree: createRootRoute(),
		history: createMemoryHistory(),
	})
	return renderToStaticMarkup(
		<RouterContextProvider router={router}>
			<MyPageView
				state={state}
				refresh={() => {}}
				logout={() => {}}
				cookieSettings={() => {}}
				liveURL={liveURL}
			/>
		</RouterContextProvider>,
	)
}
function state(overrides: Partial<MemoryState> = {}): MemoryState {
	return {
		phase: 'authenticated',
		data: mergeResponse(null, structuredClone(fixture) as MyPage),
		busy: false,
		error: overrides.error ?? null,
		receivedAt: null,
	}
}

describe('MyPage observable display', () => {
	it.each([
		['test-youtube-study-space', 'UChBj4xZePvWyGmTKct5FBcg'],
		['youtube-study-space', 'UCXuD2XmPTdpVy7zmwbFVZWg'],
		['other-project', null],
		[undefined, null],
	])(
		'uses the selected live link across work states for %s',
		(projectID, channelID) => {
			for (const currentState of [
				'work',
				'break',
				'not_seated',
				'unregistered',
			] as const) {
				const s = state()
				if (!s.data?.current.data) throw new Error('synthetic current missing')
				s.data.current.data.state = currentState
				const html = markup(
					s,
					youtubeChannelURLsForProject(projectID)?.live ?? null,
				)
				if (channelID) {
					expect(html).toContain(
						`href="https://www.youtube.com/channel/${channelID}/live" target="_blank" rel="noopener noreferrer"`,
					)
					expect(html.match(/\/live"/g)).toHaveLength(1)
				} else {
					expect(html).not.toContain('YouTubeライブを開く')
					expect(html).not.toContain('/live')
				}
			}
		},
	)
	it('distinguishes a normal zero from unavailable history in the same chart', () => {
		const s = state()
		if (!s.data) throw new Error('synthetic data missing')
		const today = s.data.recent[6]
		s.data.recent[6] = {
			date: today.date,
			data: null,
			asOf: null,
			stale: true,
			reason: 'SOURCE_UNAVAILABLE',
		}
		const html = markup(s)
		expect(html).toContain('aria-label="9月30日（水）: 0時間 0分"')
		expect(html).toContain('aria-label="10月6日（火・今日）: 取得できません"')
		// 取得できなかった日は0分の棒ではなく「—」で示す。
		expect(html).toContain('<span class="unknown-mark">—</span>')
		expect(html).toContain('情報を取得できませんでした')
	})
	it('keeps work name during break and never infers a state transition from time', () => {
		const s = state()
		if (!s.data?.current.data) throw new Error('synthetic current missing')
		s.data.current.data.state = 'break'
		s.data.current.data.workName = '<script>synthetic</script>'
		s.data.current.data.expectedEndAt = '2026-10-06T02:30:00Z'
		const html = markup(s)
		expect(html).toContain('休憩中')
		expect(html).toContain('いまの作業')
		expect(html).toContain('休憩開始')
		expect(html).toContain('休憩の終了予定を過ぎています')
		expect(html).toContain('&lt;script&gt;synthetic&lt;/script&gt;')
		expect(html).not.toContain('<script>synthetic')
	})
	it('does not render retained private values while auth is absent or unresolved', () => {
		for (const phase of [
			'anonymous',
			'bootstrapping',
			'signing-out',
		] as const) {
			const s = state()
			s.phase = phase
			const html = markup(s)
			expect(html).not.toContain('読書')
			expect(html).not.toContain('Sample')
			expect(html).not.toContain('<strong>12</strong>番席')
		}
	})
	it('gives every day including zero a named selectable button and text outside the graph', () => {
		const html = markup(state())
		expect(html).toContain('aria-label="9月30日（水）: 0時間 0分"')
		expect(html.match(/class="day-button/g)?.length).toBe(7)
		expect(html).toContain('aria-live="polite"')
	})
	it('plots a short bar on zero-minute days and scales positive minutes above it', () => {
		const s = state()
		if (!s.data) throw new Error('synthetic data missing')
		const durations = [0, 59, 60, 720, 1_440, 72_000, null]
		s.data.recent.forEach((item, index) => {
			item.data = durations[index]
		})
		const chart = markup(s).match(
			/<fieldset class="bar-chart"[^>]*>(.*?)<\/fieldset>/,
		)?.[1]
		const buttons = chart?.match(/<button\b.*?<\/button>/g) ?? []
		expect(buttons).toHaveLength(7)
		for (const index of [0, 1]) {
			expect(buttons[index]).toContain(': 0時間 0分"')
			expect(buttons[index]).toContain('class="bar" style="height:3px"')
		}
		expect(buttons[2]).toContain(': 0時間 1分"')
		expect(buttons[2]).toContain('style="height:calc(5px + (100% - 5px) * ')
		expect(buttons[3]).toContain(': 0時間 12分"')
		expect(buttons[3]).toContain(
			'style="height:calc(5px + (100% - 5px) * 0.01)"',
		)
		expect(buttons[4]).toContain(
			'style="height:calc(5px + (100% - 5px) * 0.02)"',
		)
		expect(buttons[5]).toContain('style="height:calc(5px + (100% - 5px) * 1)"')
		expect(buttons[6]).toContain('class="unknown-mark"')
		expect(buttons[6]).not.toContain('class="bar"')
	})
	it('shows the same time once per card and names the statistics time only when it lags behind', () => {
		const s = state()
		if (!s.data) throw new Error('synthetic data missing')
		const same = markup(s)
		expect(same).toContain('<p class="jst-note stats-as-of">10/6 12:00時点</p>')
		expect(same).not.toContain('集計は')
		expect(same).not.toContain('最新にする')
		s.data.current.asOf = '2026-10-06T03:05:00Z'
		const html = markup(s)
		expect(html).toContain('10/6 12:05時点')
		expect(html).toContain('集計は10/6 12:00時点')
		expect(html).toContain('最新にする')
		expect(html).not.toContain('入室状況')
		expect(html).not.toContain('作業集計')
	})
	it('marks today with its full-width style hook while week and lifetime share the base metric', () => {
		const html = markup(state())
		// metric-${key} は動的生成のため、対応するCSS規則（.metric-today）と対で保つ。
		expect(html).toContain('class="metric metric-today"')
		expect(html).toContain('class="metric metric-week"')
		expect(html).toContain('class="metric metric-lifetime"')
	})
	it('shows missing first-load values as unavailable rather than normal zero', () => {
		const s = state()
		s.data = null
		s.error = 'TEMPORARY_UNAVAILABLE'
		const html = markup(s)
		expect(html).toContain('情報を取得できませんでした')
		expect(html).not.toContain('0時間 0分')
		expect(html).not.toContain('時点')
		expect(html).not.toContain('作業サマリー')
		expect(html).not.toContain('最新の情報に更新できませんでした')
	})
	it('preserves available statistics when current work alone is unavailable', () => {
		const s = state()
		if (!s.data) throw new Error('synthetic data missing')
		s.data.current = {
			data: null,
			asOf: null,
			stale: true,
			reason: 'SOURCE_UNAVAILABLE',
		}
		s.error = 'TEMPORARY_UNAVAILABLE'
		const html = markup(s)
		expect(html).toContain('情報を取得できませんでした')
		expect(html).toContain('作業サマリー')
		expect(html).toContain('1時間 0分')
		expect(html).toContain('aria-label="直近7日の作業時間"')
		expect(html).not.toContain('現在は入室していません')
	})
	it.each([
		['HISTORY_LIMIT_EXCEEDED', '記録が多すぎて集計できませんでした。'],
		['DATA_INCONSISTENT', '記録を正しく集計できませんでした。続く場合は'],
	] as const)(
		'explains %s without inventing zero or a fetch failure',
		(reason, message) => {
			const s = state()
			if (!s.data) throw new Error('synthetic data missing')
			for (const key of ['today', 'week', 'lifetime'] as const)
				s.data.summary[key] = { data: null, asOf: null, stale: true, reason }
			s.data.recent = s.data.recent.map((item) => ({
				...item,
				data: null,
				stale: true,
				reason,
			}))
			const html = markup(s)
			expect(html).toContain(message)
			expect(html).toContain(
				'href="/contact">お問い合わせ</a>からご連絡ください。',
			)
			expect(html).not.toContain('整合性')
			expect(html).not.toContain('情報を取得できませんでした')
			expect(html).not.toContain('0時間 0分')
		},
	)
	it('labels the calendar range and today in JST across the year boundary', () => {
		const s = state()
		if (!s.data) throw new Error('synthetic data missing')
		s.data.generatedAt = '2026-12-31T15:05:00Z'
		s.data.current.asOf = '2026-12-31T15:05:00Z'
		const dates = [
			'2026-12-26',
			'2026-12-27',
			'2026-12-28',
			'2026-12-29',
			'2026-12-30',
			'2026-12-31',
			'2027-01-01',
		]
		s.data.recent = s.data.recent.map((item, index) => ({
			...item,
			date: dates[index],
		}))
		const html = markup(s)
		expect(html).toContain('12/26〜1/1')
		expect(html).toContain('1月1日（金・今日）')
		expect(html).toContain('12月31日（木）')
	})
	it('labels today by the latest fetch date shared with the summary after a current-only refresh', () => {
		const s = state()
		if (!s.data) throw new Error('synthetic data missing')
		s.data.generatedAt = '2026-10-06T14:55:00Z'
		s.data.current.asOf = '2026-10-06T15:05:00Z'
		const dates = [
			'2026-10-01',
			'2026-10-02',
			'2026-10-03',
			'2026-10-04',
			'2026-10-05',
			'2026-10-06',
			'2026-10-07',
		]
		s.data.recent = s.data.recent.map((item, index) => ({
			...item,
			date: dates[index],
		}))
		const html = markup(s)
		expect(html).toContain('10月7日（水・今日）')
		expect(html).toContain('10月6日（火）')
		expect(html).not.toContain('10月6日（火・今日）')
	})
	it('does not move today backwards when the retained current section is stale', () => {
		const s = state()
		if (!s.data) throw new Error('synthetic data missing')
		s.data.generatedAt = '2026-10-07T00:05:00Z'
		s.data.current.asOf = '2026-10-06T03:00:00Z'
		s.data.current.stale = true
		const dates = [
			'2026-10-01',
			'2026-10-02',
			'2026-10-03',
			'2026-10-04',
			'2026-10-05',
			'2026-10-06',
			'2026-10-07',
		]
		s.data.recent = s.data.recent.map((item, index) => ({
			...item,
			date: dates[index],
			asOf: '2026-10-07T00:05:00Z',
		}))
		for (const key of ['today', 'week', 'lifetime'] as const)
			s.data.summary[key].asOf = '2026-10-07T00:05:00Z'
		const html = markup(s)
		expect(html).toContain('10月7日（水・今日）')
		expect(html).not.toContain('10月6日（火・今日）')
		expect(html).not.toMatch(/\d+\/\d+の作業時間/)
		expect(html).not.toContain('週の作業時間')
	})
	it('keeps the last verified value and timestamp when a later history read fails', () => {
		const s = state()
		if (!s.data) throw new Error('synthetic data missing')
		s.data.summary.today = {
			data: 3600,
			asOf: '2026-10-05T03:00:00Z',
			stale: true,
			reason: 'SOURCE_UNAVAILABLE',
		}
		const html = markup(s)
		expect(html).toContain('1時間 0分')
		expect(html).toContain('更新できませんでした')
		expect(html).toContain('更新できませんでした · 10/5 12:00時点')
		expect(html).toContain('<p class="jst-note stats-as-of">10/6 12:00時点</p>')
	})
	it('labels a retained weekly total by the Monday it started and the day by the same date style', () => {
		const s = state()
		if (!s.data) throw new Error('synthetic data missing')
		s.data.generatedAt = '2026-10-14T00:05:00Z'
		s.data.current.asOf = '2026-10-14T00:05:00Z'
		const dates = [
			'2026-10-08',
			'2026-10-09',
			'2026-10-10',
			'2026-10-11',
			'2026-10-12',
			'2026-10-13',
			'2026-10-14',
		]
		s.data.recent = s.data.recent.map((item, index) => ({
			...item,
			date: dates[index],
		}))
		const html = markup(s)
		// 取得は10/6（火）なので、保持した週の合計は10/5（月）からの週。
		expect(html).toContain('10/5（月）からの週')
		expect(html).toContain('10/6の作業時間')
		expect(html).not.toContain('10/06')
		expect(html).not.toContain('今週')
	})
	it('says what to do when a registered-looking account has no record yet', () => {
		const s = state()
		if (!s.data?.current.data) throw new Error('synthetic current missing')
		s.data.current.data.state = 'unregistered'
		const html = markup(s)
		expect(html).toContain('記録なし')
		expect(html).not.toContain('未登録')
		expect(html).toContain(
			'「!in」で入室すると、作業時間がここに記録されます。',
		)
		expect(html).toContain(
			'右上のアイコンから、ログイン中のチャンネルを確認してください。',
		)
	})
	it('names the auto-exit time for work and the break end for a break', () => {
		const s = state()
		if (!s.data?.current.data) throw new Error('synthetic current missing')
		s.data.current.data.state = 'work'
		expect(markup(s)).toContain('自動退室予定')
		s.data.current.data.state = 'break'
		const html = markup(s)
		expect(html).toContain('休憩終了予定')
		expect(html).not.toContain('自動退室予定')
	})
	it('does not offer a refresh for statistics that are newer than current work', () => {
		const s = state()
		if (!s.data) throw new Error('synthetic data missing')
		s.data.current.asOf = '2026-10-06T02:55:00Z'
		const html = markup(s)
		expect(html).not.toContain('最新にする')
		expect(html).not.toContain('集計は')
		expect(html).toContain('<p class="jst-note stats-as-of">10/6 12:00時点</p>')
	})
	it('calls retained values by their own date, never today or this week, while an update has failed', () => {
		const s = state({ error: 'TEMPORARY_UNAVAILABLE' })
		const html = markup(s)
		// 取得は10/6（火）。基準日が最後の成功で止まっていても、今日・今週とは呼ばない。
		expect(html).toContain('10/6の作業時間')
		expect(html).toContain('10/5（月）からの週')
		expect(html).not.toMatch(/今日<\/dt>|今週/)
		expect(html).not.toContain('・今日')
		expect(html).not.toContain('is-today')
		expect(markup(state())).toContain('・今日')
	})
	it.each([
		['work', 'standard', '<strong>12</strong>番席', 'VIP'],
		['break', 'standard', '<strong>12</strong>番席', 'VIP'],
		['work', 'member', 'VIP<strong>12</strong>番席', null],
		['break', 'member', 'VIP<strong>12</strong>番席', null],
	] as const)(
		'names the %s seat in the %s room the way the bot replies do',
		(currentState, roomType, expected, absent) => {
			const s = state()
			if (!s.data?.current.data) throw new Error('synthetic current missing')
			s.data.current.data.state = currentState
			s.data.current.data.roomType = roomType
			const html = markup(s)
			expect(html).toContain(`<span class="seat-location">${expected}</span>`)
			if (absent) expect(html).not.toContain(absent)
			expect(html).not.toMatch(/通常ルーム|メンバールーム|席 <strong>/)
		},
	)
	it('renders footer navigation as fixed in-app routes without external link attributes', () => {
		const html = markup(state())
		expect(html).toContain('href="/privacy">プライバシー</a>')
		expect(html).toContain('href="/terms">利用規約</a>')
		expect(html).toContain('href="/contact">お問い合わせ</a>')
		// 外部リンクの安全属性は内部遷移に付与しない。
		expect(html).not.toContain('href="/privacy" target=')
		expect(html).not.toContain('href="/terms" target=')
	})
})
