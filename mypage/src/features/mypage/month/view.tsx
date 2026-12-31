import { Link } from '@tanstack/react-router'
import { type ReactNode, useId, useState, useSyncExternalStore } from 'react'
import { formatShortDuration } from '../../../lib/format'
import type { ReasonCode } from '../contract'
import { timestamp, useRefreshBlock } from '../view'
import { Calendar, Legend } from './calendar'
import type { MonthHistory } from './contract'
import { DayDetail } from './day-detail'
import type { MonthMemory, MonthState } from './memory'
import { PAST_MONTH_NOTICE, SHOW_PAST_MONTHS } from './plan-copy'

// 月の記録は、通信が戻っただけでは取り直さない。ホームの自動更新の文は使わず、押し直してもらう。
const OFFLINE_NOTE =
	'オフラインです。通信が戻ってから、もう一度お試しください。'
function monthLabel(month: string) {
	return `${Number(month.slice(0, 4))}年${Number(month.slice(5))}月`
}
// 年が今月と同じなら年を省く。今月が分からなければ省かない。
function monthName(month: string, currentMonth: string | null) {
	return month.slice(0, 4) === currentMonth?.slice(0, 4)
		? `${Number(month.slice(5))}月`
		: monthLabel(month)
}
// 開いたときに選んでおく日。今月は今日、終わった月は最後に記録がある日。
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
				正しく集計できない日があるため、月の合計は表示していません。続く場合は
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
						<dt className="sr-only">合計</dt>
						<dd className="month-total-value">
							{formatShortDuration(data.total.workSec)}
						</dd>
					</div>
				</dl>
			)}
			<div className="month-split">
				<div>
					<Calendar
						month={data.month}
						days={data.days}
						selected={day.date}
						today={today}
						labelledBy={labelledBy}
						select={setChosen}
					/>
					<Legend unknown={data.days.some((item) => item.workSec === null)} />
				</div>
				<DayDetail day={day} today={today} />
			</div>
			{data.month === data.firstMonth && (
				<p className="jst-note">
					くわしい記録は{monthLabel(data.firstMonth)}
					の途中から残しています。それより前の日は、来ていても記録は表示されません。
				</p>
			)}
		</>
	)
}

export function MonthCards({ memory }: { memory: MonthMemory }) {
	const state = useSyncExternalStore(memory.subscribe, memory.getSnapshot)
	const blocked = useRefreshBlock(() => memory.retryWait, OFFLINE_NOTE)
	return (
		<MonthCardsView
			state={state}
			blocked={blocked}
			pastMonths={SHOW_PAST_MONTHS}
			open={(month) => memory.open(month)}
			retry={() => memory.retry()}
		/>
	)
}

export function MonthCardsView({
	state,
	blocked,
	pastMonths,
	open,
	retry,
}: {
	state: MonthState
	blocked: string | null
	pastMonths: boolean
	open: (month: string | null) => void
	retry: () => void
}) {
	const { data, month, busy, error, gated, previous, next } = state
	const label = useId()
	const currentMonth = state.isCurrent ? month : (data?.currentMonth ?? null)
	if (state.missing) return null
	// 更新できていない間と、失敗の後に取り直している間は、残した記録の「今日」が古いかもしれないので示さない。
	const today =
		data && state.isCurrent && !error && !state.held && !blocked
			? data.days[data.days.length - 1].date
			: null
	// 今月より前の月を開けなかったときは、次の月が分からず移動ボタンが使えないことがあるため、必ず戻る手段を置く。
	const backToCurrent = !state.isCurrent && (
		<button className="button" type="button" onClick={() => open(null)}>
			今月に戻る
		</button>
	)
	return (
		<section
			className="card month-card"
			aria-labelledby="month-heading"
			aria-busy={busy}
		>
			<h2 id="month-heading" className="sr-only">
				月のふり返り
			</h2>
			<div className="month-nav">
				{pastMonths && (
					<MonthButton
						label="前の月"
						enabled={previous !== null && !busy}
						onPress={() => open(previous)}
					>
						<Chevron direction="left" />
					</MonthButton>
				)}
				<p className="month-name" id={label} aria-live="polite">
					{month === null ? (
						'今月'
					) : (
						<>
							<span aria-hidden="true">{monthName(month, currentMonth)}</span>
							<span className="sr-only">{monthLabel(month)}</span>
						</>
					)}
				</p>
				{pastMonths && (
					<MonthButton
						label="次の月"
						enabled={next !== null}
						onPress={() => open(next)}
					>
						<Chevron direction="right" />
					</MonthButton>
				)}
			</div>
			{gated ? (
				<div className="month-gate" role="status">
					<p>{PAST_MONTH_NOTICE}</p>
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
	)
}
