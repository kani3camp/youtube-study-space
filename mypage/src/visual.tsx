// 開発サーバー専用の合成検証エントリーポイント。index.htmlと本番ビルド入力から除外する。
// 製品ランタイムのモックモードは有効にしない。
import {
	createMemoryHistory,
	createRootRoute,
	createRouter,
	RouterContextProvider,
} from '@tanstack/react-router'
import { useState } from 'react'
import { createRoot } from 'react-dom/client'
import fixture from '../../docs/mypage/fixtures/available.json'
import partialFixture from '../../docs/mypage/fixtures/partial.json'
import type { MyPage } from './features/mypage/contract'
import { type MemoryState, mergeResponse } from './features/mypage/memory'
import { shiftMonth } from './features/mypage/month/contract'
import { syntheticMonth } from './features/mypage/month/fixture'
import type { MonthState } from './features/mypage/month/memory'
import { MonthCardsView } from './features/mypage/month/view'
import { MyPageView } from './features/mypage/view'
import { youtubeChannelURLsForProject } from './youtube-channel'
import './style.css'

const october = syntheticMonth(
	'2026-10',
	{
		1: [
			['20:10', '21:00', '簿記の問題集'],
			['21:00', '21:10', null],
			['21:10', '22:20', '簿記の問題集'],
		],
		2: [['06:40', '07:10', '英単語']],
		3: [
			['10:00', '12:10', '確定申告の準備'],
			['12:10', '13:00', null],
			['13:00', '15:00', '確定申告の準備'],
			['23:20', '24:00', '読書'],
		],
		4: [['00:00', '00:45', '読書']],
		5: [['19:00', '19:20', null]],
		6: [
			['06:40', '07:10', '英単語'],
			['09:30', '10:40', 'ブログの下書き'],
			['10:40', '10:55', null],
			['10:55', 'now', '簿記の問題集'],
		],
	},
	{ asOf: '2026-10-06T03:00:00Z' },
)
const septemberNames = [
	'簿記の問題集',
	'英単語',
	'読書',
	'ブログの下書き',
	'部屋の片付け',
	'確定申告の準備',
	'洗濯物をたたむ',
	'',
]
const september = syntheticMonth(
	'2026-09',
	Object.fromEntries(
		Array.from({ length: 30 }, (_, index) => index + 1)
			.filter((day) => day % 7 !== 6 && day % 5 !== 3)
			.map((day) => [
				day,
				[
					['06:40', '07:10', septemberNames[(day * 3) % 8]],
					['20:00', `2${day % 4}:40`, septemberNames[day % 5]],
				],
			]),
	),
	{ currentMonth: '2026-10', asOf: '2026-10-06T03:00:00Z' },
)

// 月の記録の表示確認。?months= を付けたときだけ出す。今月より前の月は premium のときだけ見せる。
function VisualMonths({ mode }: { mode: string }) {
	const pastMonths = ['past', 'gated', 'past-failure'].includes(mode)
	const [month, setMonth] = useState<string | null>(
		pastMonths ? '2026-09' : null,
	)
	const premium = mode === 'past'
	const current = structuredClone(october)
	if (mode === 'long')
		for (const segment of current.days[5].segments)
			if (segment.workName)
				segment.workName =
					'途中で省略せずに読めることを確かめる長い作業名'.repeat(5)
	if (mode === 'long')
		current.days[5].segments[0].workName =
			'LongWorkNameWithoutAnySpaces'.repeat(6)
	if (mode === 'partial') {
		const missing = {
			availability: 'unavailable',
			reasonCode: 'DATA_INCONSISTENT',
			workSec: null,
		} as const
		Object.assign(current, {
			availability: 'partial',
			reasonCode: 'DATA_INCONSISTENT',
			total: missing,
		})
		current.days[2] = { ...current.days[2], ...missing, segments: [] }
	}
	const data = month === null ? current : month === '2026-09' ? september : null
	const waiting = mode === 'loading' || mode === 'failure'
	const pastFailure = mode === 'past-failure' && month !== null
	const state: MonthState = {
		month: waiting ? null : (month ?? '2026-10'),
		isCurrent: month === null,
		data: waiting || (month !== null && !premium) ? null : data,
		busy: mode === 'loading',
		error:
			mode === 'failure' || mode === 'stale' || pastFailure
				? 'TEMPORARY_UNAVAILABLE'
				: null,
		held: mode === 'stale',
		gated: month !== null && !premium && !pastFailure,
		previous: month === null && !waiting ? '2026-09' : null,
		next: month === null || pastFailure ? null : shiftMonth(month, 1),
		missing: false,
	}
	return (
		<MonthCardsView
			state={state}
			blocked={null}
			pastMonths={pastMonths}
			open={(target) => setMonth(target === '2026-10' ? null : target)}
			retry={() => {}}
		/>
	)
}

function VisualApp({
	initial,
	months,
}: {
	initial: MemoryState
	months: string | null
}) {
	const [state, setState] = useState(initial)
	return (
		<MyPageView
			state={state}
			refresh={() => {}}
			logout={() => setState({ ...state, phase: 'anonymous', data: null })}
			cookieSettings={() => {}}
			liveURL={
				youtubeChannelURLsForProject(import.meta.env.VITE_FIREBASE_PROJECT_ID)
					?.live ?? null
			}
			months={months && <VisualMonths mode={months} />}
		/>
	)
}

if (import.meta.env.DEV) {
	const mode = new URLSearchParams(location.search).get('state')
	const sample = structuredClone(
		mode === 'partial' ? partialFixture : fixture,
	) as MyPage
	if (mode === 'avatar-failure' && sample.account.data)
		sample.account.data.avatarUrl =
			'https://invalid.example/synthetic-avatar.png'
	if (
		(mode === 'long-handle' || mode === 'long-identity') &&
		sample.account.data
	) {
		if (mode === 'long-identity')
			sample.account.data.displayName = 'LongChannelNameWithoutSpaces'.repeat(3)
		sample.account.data.handle = `@${'longhandle0123456789'.repeat(2)}`
	}
	if (sample.current.data) {
		if (mode === 'break' || mode === 'member-break')
			sample.current.data.state = 'break'
		if (mode === 'member-work' || mode === 'member-break')
			sample.current.data.roomType = 'member'
		if (mode === 'not-seated') sample.current.data.state = 'not_seated'
		if (mode === 'unregistered') sample.current.data.state = 'unregistered'
		if (mode === 'long')
			sample.current.data.workName =
				'長い作業名の確認です。途中で省略せず、内容がすべて読めることを確認するための合成文章です。'.repeat(
					4,
				)
		if (mode === 'overdue')
			sample.current.data.expectedEndAt = '2026-10-06T02:30:00Z'
	}
	if (mode === 'zero' && sample.summary.data) {
		for (const metric of Object.values(sample.summary.data))
			if (metric.workSec !== null) metric.workSec = 0
	}
	const state: MemoryState = {
		phase: 'authenticated',
		data: mergeResponse(null, sample),
		busy: false,
		error: null,
		held: false,
		receivedAt: Date.parse(sample.generatedAt),
	}
	if (mode === 'lagging' && state.data)
		state.data.current.asOf = '2026-10-06T03:05:00Z'
	if (mode === 'metadata-expired') {
		sample.account = {
			availability: 'unavailable',
			reasonCode: 'METADATA_TOO_OLD',
			data: null,
		}
		state.data = mergeResponse(state.data, sample)
	}
	if (mode === 'loading') {
		state.busy = true
		state.data = null
	}
	if (mode === 'failure') {
		state.error = 'TEMPORARY_UNAVAILABLE'
		state.data = null
		state.receivedAt = null
	}
	if (mode === 'refresh-failure') {
		state.error = 'TEMPORARY_UNAVAILABLE'
		state.held = true
	}
	if (mode === 'metadata-failure' && state.data)
		state.data.account = {
			data: null,
			asOf: null,
			stale: true,
			reason: 'METADATA_TOO_OLD',
		}
	const root = document.getElementById('root')
	if (root)
		createRoot(root).render(
			// MyPageView の内部遷移は TanStack Router の Link を使うため、
			// 表示確認でもルーターの文脈だけ用意する（遷移の検証は対象外）。
			<RouterContextProvider
				router={createRouter({
					routeTree: createRootRoute(),
					history: createMemoryHistory(),
				})}
			>
				<VisualApp
					initial={state}
					months={new URLSearchParams(location.search).get('months')}
				/>
			</RouterContextProvider>,
		)
}
