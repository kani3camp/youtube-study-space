import { Link } from '@tanstack/react-router'
import {
	type KeyboardEvent,
	type ReactNode,
	useId,
	useRef,
	useState,
	useSyncExternalStore,
} from 'react'
import { formatShortDuration } from '../../../lib/format'
import type { ReasonCode } from '../contract'
import { dateLabel, timestamp, useRefreshBlock } from '../view'
import {
	daysInMonth,
	type MonthDay,
	type MonthHistory,
	type MonthSegment,
} from './contract'
import type { MonthMemory, MonthState } from './memory'
import { PAST_MONTH_NOTICE } from './plan-copy'

const WEEKDAYS = ['月', '火', '水', '木', '金', '土', '日']
const TOP_NAMES = 5
// 月の記録は、通信が戻っただけでは取り直さない。ホームの自動更新の文は使わず、押し直してもらう。
const OFFLINE_NOTE =
	'オフラインです。通信が戻ってから、もう一度お試しください。'
const clock = new Intl.DateTimeFormat('ja-JP', {
	timeZone: 'Asia/Tokyo',
	hour: '2-digit',
	minute: '2-digit',
	hourCycle: 'h23',
})

function monthLabel(month: string) {
	return `${Number(month.slice(0, 4))}年${Number(month.slice(5))}月`
}
function workNameLabel(name: string) {
	return name.trim() ? name : '作業名は未設定'
}
// 濃さの段階。作業が0分でも、休憩などの記録があれば来た日として1段目にする。
function shadeOf(day: MonthDay) {
	if (day.workSec === null) return 'unknown'
	if (day.workSec >= 3 * 3600) return 3
	if (day.workSec >= 3600) return 2
	return day.segments.length > 0 ? 1 : 0
}
function dayDescription(day: MonthDay) {
	if (day.workSec === null) return '取得できません'
	if (day.segments.length === 0) return '記録なし'
	return day.workSec === 0 ? '休憩の記録のみ' : formatShortDuration(day.workSec)
}
// 開いたときに選んでおく日。今月は今日、終わった月は最後に来た日。
function initialDate(data: MonthHistory) {
	const last = data.days[data.days.length - 1]
	if (data.month === data.currentMonth) return last.date
	return (
		data.days.findLast((day) => day.segments.length > 0)?.date ??
		data.days[0].date
	)
}

function MissingReason({ reason }: { reason: ReasonCode | null }) {
	if (reason === 'HISTORY_LIMIT_EXCEEDED')
		return <>記録が多すぎて集計できませんでした。</>
	if (reason === 'DATA_INCONSISTENT')
		return (
			<>
				正しく集計できない日があるため、月の合計などは表示していません。続く場合は
				<Link to="/contact">お問い合わせ</Link>からご連絡ください。
			</>
		)
	return <>情報を取得できませんでした。</>
}

function Chevron({ direction }: { direction: 'left' | 'right' }) {
	return (
		<svg
			viewBox="0 0 24 24"
			fill="none"
			stroke="currentColor"
			strokeWidth="2"
			strokeLinecap="round"
			strokeLinejoin="round"
			aria-hidden="true"
		>
			<path d={direction === 'left' ? 'M15 5l-7 7 7 7' : 'M9 5l7 7-7 7'} />
		</svg>
	)
}

// 押せない間もフォーカスを失わないよう、disabledではなくaria-disabledを使う。
function MonthButton({
	label,
	enabled,
	onPress,
	children,
}: {
	label: string
	enabled: boolean
	onPress: () => void
	children: ReactNode
}) {
	return (
		<button
			className="month-button"
			type="button"
			aria-label={label}
			aria-disabled={!enabled}
			onClick={() => {
				if (enabled) onPress()
			}}
		>
			{children}
		</button>
	)
}

function Calendar({
	data,
	selected,
	today,
	labelledBy,
	select,
}: {
	data: MonthHistory
	selected: string
	today: string | null
	labelledBy: string
	select: (date: string) => void
}) {
	const grid = useRef<HTMLTableElement>(null)
	const hint = useId()
	const total = daysInMonth(data.month)
	// 月曜始まり。日付だけの計算なので、UTCの0時で曜日を求める。
	const lead = (new Date(`${data.month}-01T00:00:00Z`).getUTCDay() + 6) % 7
	const weeks = Array.from(
		{ length: Math.ceil((lead + total) / 7) },
		(_, week) =>
			Array.from({ length: 7 }, (_, column) => week * 7 + column - lead + 1),
	)
	const move = (event: KeyboardEvent, number: number) => {
		const column = (lead + number - 1) % 7
		const target = {
			ArrowLeft: number - 1,
			ArrowRight: number + 1,
			ArrowUp: number - 7,
			ArrowDown: number + 7,
			Home: Math.max(1, number - column),
			End: Math.min(data.days.length, number + 6 - column),
		}[event.key]
		if (target === undefined) return
		event.preventDefault()
		const day = data.days[target - 1]
		if (!day) return
		select(day.date)
		grid.current
			?.querySelector<HTMLElement>(`[data-date="${day.date}"]`)
			?.focus()
	}
	return (
		<table
			className="month-calendar"
			aria-labelledby={labelledBy}
			aria-describedby={hint}
			ref={grid}
		>
			<caption className="sr-only" id={hint}>
				日付を選ぶと、その日の記録を表示します。矢印キーで日付を移動できます。
			</caption>
			<thead>
				<tr>
					{WEEKDAYS.map((day) => (
						<th key={day} scope="col" abbr={`${day}曜日`}>
							{day}
						</th>
					))}
				</tr>
			</thead>
			<tbody>
				{weeks.map((week) => (
					<tr key={week[0]}>
						{week.map((number) => {
							if (number < 1 || number > total) return <td key={number} />
							const day = data.days[number - 1]
							// まだ来ていない日は、記録なしに見えないよう押せない数字だけにする。
							if (!day)
								return (
									<td key={number} className="month-future">
										{number}
									</td>
								)
							const isToday = day.date === today
							return (
								<td key={number}>
									<button
										className={`month-day shade-${shadeOf(day)}${isToday ? ' is-today' : ''}`}
										type="button"
										data-date={day.date}
										// Tabで止まるのは選択中の1日だけにし、ほかの日へは矢印キーで動く。
										tabIndex={day.date === selected ? 0 : -1}
										aria-pressed={day.date === selected}
										aria-current={isToday ? 'date' : undefined}
										aria-label={`${dateLabel(day.date, today)}: ${dayDescription(day)}`}
										onClick={() => select(day.date)}
										onKeyDown={(event) => move(event, number)}
									>
										{number}
									</button>
								</td>
							)
						})}
					</tr>
				))}
			</tbody>
		</table>
	)
}

function Legend({ unknown }: { unknown: boolean }) {
	return (
		<ul className="month-legend" aria-label="色の濃さが表す作業時間">
			<li>
				<span className="legend-mark shade-1" aria-hidden="true" />
				1時間未満
			</li>
			<li>
				<span className="legend-mark shade-2" aria-hidden="true" />
				1〜3時間
			</li>
			<li>
				<span className="legend-mark shade-3" aria-hidden="true" />
				3時間以上
			</li>
			{unknown && (
				<li>
					<span className="legend-mark shade-unknown" aria-hidden="true" />
					取得できない日
				</li>
			)}
		</ul>
	)
}

function SegmentItem({ segment }: { segment: MonthSegment }) {
	const rest = segment.type === 'break'
	const end = segment.continuesToNextDay
		? '24:00'
		: clock.format(new Date(segment.endedAt))
	const notes = [
		segment.continuesFromPreviousDay && '前日から',
		segment.continuesToNextDay && '翌日へ',
		segment.ongoing && (rest ? '休憩中' : '作業中'),
	].filter((note): note is string => !!note)
	return (
		<li className={rest ? 'segment is-rest' : 'segment'}>
			<span className="segment-time">
				{clock.format(new Date(segment.startedAt))}〜{!segment.ongoing && end}
			</span>
			<span className="segment-name">
				{rest ? '休憩' : workNameLabel(segment.workName ?? '')}
				{notes.length > 0 && (
					<span className="segment-note">{notes.join('・')}</span>
				)}
			</span>
			<span className="segment-duration">
				{formatShortDuration(segment.durationSec)}
			</span>
		</li>
	)
}

function DayDetail({ day, today }: { day: MonthDay; today: string | null }) {
	const heading = useId()
	return (
		<section className="month-detail" aria-labelledby={heading}>
			<h3 className="month-detail-heading" id={heading}>
				<span>{dateLabel(day.date, today)}</span>{' '}
				<strong>
					{day.workSec === null ? '' : formatShortDuration(day.workSec)}
				</strong>
			</h3>
			{day.workSec === null ? (
				<p className="muted">この日の記録を取得できませんでした。</p>
			) : day.segments.length === 0 ? (
				<p className="muted">この日の記録はありません。</p>
			) : (
				<ul className="segment-list">
					{day.segments.map((segment) => (
						<SegmentItem key={segment.startedAt} segment={segment} />
					))}
				</ul>
			)}
		</section>
	)
}

function MonthBody({
	data,
	today,
	labelledBy,
}: {
	data: MonthHistory
	today: string | null
	labelledBy: string
}) {
	const [chosen, setChosen] = useState<string | null>(null)
	// 月が替わったら、前の月で選んだ日を引き継がない。
	const day =
		data.days.find((item) => item.date === chosen) ??
		data.days.find((item) => item.date === initialDate(data)) ??
		data.days[0]
	return (
		<>
			{data.total.workSec === null ? (
				<p className="stale-note">
					<MissingReason reason={data.reasonCode} />
				</p>
			) : (
				<dl className="month-total">
					<div className="month-total-item">
						<dt className="month-total-label">合計</dt>
						<dd className="month-total-value">
							{formatShortDuration(data.total.workSec)}
						</dd>
					</div>
					<div className="month-total-item">
						<dt className="month-total-label">来た日</dt>
						<dd className="month-total-value">{data.activeDays}日</dd>
					</div>
				</dl>
			)}
			<div className="month-split">
				<div>
					<Calendar
						data={data}
						selected={day.date}
						today={today}
						labelledBy={labelledBy}
						select={setChosen}
					/>
					<Legend unknown={data.days.some((item) => item.workSec === null)} />
				</div>
				<DayDetail day={day} today={today} />
			</div>
			<p className="jst-note">日本時間（JST） · 合計は休憩を除く</p>
			{data.month === data.firstMonth && (
				<p className="jst-note">
					くわしい記録は{monthLabel(data.firstMonth)}
					の途中から残しています。それより前の日は、来ていても記録は表示されません。
				</p>
			)}
		</>
	)
}

function NamesCard({ data }: { data: MonthHistory }) {
	const [expanded, setExpanded] = useState(false)
	const list = useId()
	const names = data.workNames
	// 残りが1件だけなら、まとめずにそのまま出す。
	const collapsible = names.length > TOP_NAMES + 1
	const rows = collapsible && !expanded ? names.slice(0, TOP_NAMES) : names
	const rest = names.slice(rows.length)
	const restSec = rest.reduce((sum, item) => sum + item.workSec, 0)
	const max = Math.max(1, restSec, names[0]?.workSec ?? 0)
	const bar = (seconds: number) => ({ width: `${(seconds / max) * 100}%` })
	return (
		<section className="card names-card" aria-labelledby="names-heading">
			<h2 id="names-heading">
				作業名ごとの時間
				<span className="names-month">{monthLabel(data.month)}</span>
			</h2>
			{names.length === 0 ? (
				<p className="muted names-empty">この月の作業の記録はありません。</p>
			) : (
				<ul className="names-list" id={list}>
					{rows.map((item) => (
						<li key={item.name}>
							<span className="names-row">
								<span className="names-name">{workNameLabel(item.name)}</span>
								<span className="names-duration">
									{formatShortDuration(item.workSec)}
								</span>
							</span>
							<span
								className="names-bar"
								style={bar(item.workSec)}
								aria-hidden="true"
							/>
						</li>
					))}
					{rest.length > 0 && (
						<li>
							<span className="names-row">
								<span className="names-name">そのほか（{rest.length}件）</span>
								<span className="names-duration">
									{formatShortDuration(restSec)}
								</span>
							</span>
							<span
								className="names-bar is-rest"
								style={bar(restSec)}
								aria-hidden="true"
							/>
						</li>
					)}
				</ul>
			)}
			{collapsible && (
				<button
					className="text-button names-toggle"
					type="button"
					aria-expanded={expanded}
					aria-controls={list}
					onClick={() => setExpanded(!expanded)}
				>
					{expanded ? '上位だけを表示' : 'すべて表示'}
				</button>
			)}
		</section>
	)
}

export function MonthCards({ memory }: { memory: MonthMemory }) {
	const state = useSyncExternalStore(memory.subscribe, memory.getSnapshot)
	const blocked = useRefreshBlock(() => memory.retryWait, OFFLINE_NOTE)
	return (
		<MonthCardsView
			state={state}
			blocked={blocked}
			open={(month) => memory.open(month)}
			retry={() => memory.retry()}
		/>
	)
}

export function MonthCardsView({
	state,
	blocked,
	open,
	retry,
}: {
	state: MonthState
	blocked: string | null
	open: (month: string | null) => void
	retry: () => void
}) {
	const { data, month, busy, error, gated, previous, next } = state
	const label = useId()
	if (state.missing) return null
	// 更新できていない間は、残した記録の「今日」が古いかもしれないので示さない。
	const today =
		data && state.isCurrent && !error && !blocked
			? data.days[data.days.length - 1].date
			: null
	// 今月より前の月を開けなかったときは、次の月が分からず移動ボタンが使えないことがあるため、必ず戻る手段を置く。
	const backToCurrent = !state.isCurrent && (
		<button className="button" type="button" onClick={() => open(null)}>
			今月に戻る
		</button>
	)
	const showNames = !gated && !!data && data.total.workSec !== null
	return (
		<>
			<section
				className={showNames ? 'card month-card' : 'card month-card is-wide'}
				aria-labelledby="month-heading"
				aria-busy={busy}
			>
				<h2 id="month-heading">月のふり返り</h2>
				<div className="month-nav">
					<MonthButton
						label="前の月"
						enabled={previous !== null && !busy}
						onPress={() => open(previous)}
					>
						<Chevron direction="left" />
					</MonthButton>
					<p className="month-name" id={label} aria-live="polite">
						{month === null ? '今月' : monthLabel(month)}
					</p>
					<MonthButton
						label="次の月"
						enabled={next !== null}
						onPress={() => open(next)}
					>
						<Chevron direction="right" />
					</MonthButton>
				</div>
				{gated ? (
					<div className="month-gate" role="status">
						<p className="month-gate-title">{PAST_MONTH_NOTICE.title}</p>
						<p>{PAST_MONTH_NOTICE.body}</p>
						{backToCurrent}
					</div>
				) : data ? (
					<>
						<MonthBody
							key={data.month}
							data={data}
							today={today}
							labelledBy={label}
						/>
						{error && (
							<div className="month-retry">
								<p className="stale-note" role="status">
									{blocked ??
										`更新できませんでした · ${timestamp(data.generatedAt)}時点`}
								</p>
								<button
									className="text-button"
									type="button"
									onClick={retry}
									disabled={!!blocked}
								>
									再試行
								</button>
								{backToCurrent}
							</div>
						)}
					</>
				) : error ? (
					<div className="month-failure">
						<p className="muted" role="alert">
							{blocked ??
								'月の記録を取得できませんでした。記録が消えたわけではありません。'}
						</p>
						<div className="month-failure-actions">
							<button
								className="button"
								type="button"
								onClick={retry}
								disabled={!!blocked}
							>
								再読み込み
							</button>
							{backToCurrent}
						</div>
					</div>
				) : (
					<>
						<p className="sr-only" role="status">
							読み込んでいます…
						</p>
						<div className="skeleton skeleton-month" aria-hidden="true">
							<span />
							<span />
						</div>
					</>
				)}
			</section>
			{showNames && <NamesCard key={data.month} data={data} />}
		</>
	)
}
