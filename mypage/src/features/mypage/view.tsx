import { Link } from '@tanstack/react-router'
import {
	type ReactNode,
	useEffect,
	useRef,
	useState,
	useSyncExternalStore,
} from 'react'
import { AccountAvatar } from '../../components/avatar'
import { ExternalLink, guideURL } from '../../components/links'
import { Icon, SiteHeader } from '../../components/site-header'
import { formatWorkSeconds } from '../../lib/format'
import type { Account, Current, ReasonCode } from './contract'
import {
	jstDate,
	type MemoryState,
	type Retained,
	type ViewData,
} from './memory'

const dateTime = new Intl.DateTimeFormat('ja-JP', {
	timeZone: 'Asia/Tokyo',
	month: 'numeric',
	day: 'numeric',
	hour: '2-digit',
	minute: '2-digit',
})
const clock = new Intl.DateTimeFormat('ja-JP', {
	timeZone: 'Asia/Tokyo',
	hour: '2-digit',
	minute: '2-digit',
	hour12: false,
})
const weekday = new Intl.DateTimeFormat('ja-JP', {
	timeZone: 'Asia/Tokyo',
	weekday: 'short',
})
function weekdayLabel(date: string) {
	return weekday.format(new Date(`${date}T00:00:00+09:00`))
}
export function dateLabel(date: string, today?: string | null) {
	return `${Number(date.slice(5, 7))}月${Number(date.slice(8))}日（${weekdayLabel(date)}${date === today ? '・今日' : ''}）`
}
function shortDate(date: string) {
	return `${Number(date.slice(5, 7))}/${Number(date.slice(8))}`
}
// 日付（JST）が属する週の月曜日。日付だけの計算なので、UTCの0時で曜日を求める。
function mondayOf(date: string) {
	const day = new Date(`${date}T00:00:00Z`)
	day.setUTCDate(day.getUTCDate() - ((day.getUTCDay() + 6) % 7))
	return day.toISOString().slice(0, 10)
}

const OFFLINE_NOTE = 'オフラインです。通信が戻ると自動で更新します。'
const RATE_LIMITED_NOTE = 'いまは更新できません。少し待ってからお試しください。'

function subscribeOnline(notify: () => void) {
	window.addEventListener('online', notify)
	window.addEventListener('offline', notify)
	return () => {
		window.removeEventListener('online', notify)
		window.removeEventListener('offline', notify)
	}
}
// 更新が押せない理由。429の待機の残りは、描画のたびと、タイマーの発火時に取り直す。
// 発火時にまだ残っていれば（端末の時計が動いたとき）、残りに合わせて設定し直す。
export function useRefreshBlock(
	retryWait: () => number,
	offlineNote = OFFLINE_NOTE,
) {
	const online = useSyncExternalStore(
		subscribeOnline,
		() => navigator.onLine,
		() => true,
	)
	const waiting = retryWait() > 0
	const [round, tick] = useState(0)
	// biome-ignore lint/correctness/useExhaustiveDependencies: retryWaitは毎回作られる関数で、roundは再設定のための合図
	useEffect(() => {
		const rest = retryWait()
		if (rest <= 0) return
		const timer = setTimeout(() => tick((count) => count + 1), rest + 50)
		return () => clearTimeout(timer)
	}, [waiting, round])
	if (!online) return offlineNote
	return waiting ? RATE_LIMITED_NOTE : null
}

export function timestamp(value: string | null) {
	return value && Number.isFinite(Date.parse(value))
		? dateTime.format(new Date(value))
		: '時刻不明'
}
function time(value: string | null) {
	return value && Number.isFinite(Date.parse(value))
		? clock.format(new Date(value))
		: '—'
}

function DurationValue({ seconds }: { seconds: number | null }) {
	const text = formatWorkSeconds(seconds)
	const parts = /^(\d+)時間 (\d+)分$/.exec(text)
	if (!parts) return <span className="duration-unavailable">{text}</span>
	return (
		<span className="duration-value">
			<span className="sr-only">{text}</span>
			<span className="duration-part" aria-hidden="true">
				<span className="duration-number">{parts[1]}</span>
				<span className="duration-unit">時間</span>
			</span>
			<span className="duration-part" aria-hidden="true">
				<span className="duration-number">{parts[2]}</span>
				<span className="duration-unit">分</span>
			</span>
		</span>
	)
}

function Skeleton({ area }: { area: 'current' | 'summary' | 'recent' }) {
	return (
		<div className={`skeleton skeleton-${area}`} aria-hidden="true">
			<span />
			<span />
			<span />
		</div>
	)
}

function StaleNote({
	value,
	sharedAsOf,
}: {
	value: Retained<unknown>
	sharedAsOf?: string | null
}) {
	if (!value.stale) return null
	if (value.reason === 'METADATA_TOO_OLD')
		return (
			<p className="stale-note" role="status">
				チャンネル名やアイコンを表示できません。この画面を閉じて、少し待ってから右上の「更新」を押してください（チャンネルが非公開の場合は表示されません）。
			</p>
		)
	if (value.data === null) {
		const explanations: Partial<Record<ReasonCode, string>> = {
			HISTORY_LIMIT_EXCEEDED: '記録が多すぎて集計できませんでした。',
			DATA_INCONSISTENT: '記録を正しく集計できませんでした。続く場合は',
		}
		const explanation = value.reason ? explanations[value.reason] : undefined
		if (explanation)
			return (
				<p className="stale-note">
					{explanation}
					<Link to="/contact">お問い合わせ</Link>
					からご連絡ください。
				</p>
			)
	}
	return (
		<p className="stale-note">
			{value.data === null
				? '情報を取得できませんでした'
				: '更新できませんでした'}
			{value.data !== null && value.asOf && value.asOf !== sharedAsOf && (
				<> · {timestamp(value.asOf)}時点</>
			)}
		</p>
	)
}

function CurrentCard({
	value,
	busy,
	retry,
	blocked,
	liveURL,
}: {
	value?: Retained<Current>
	busy: boolean
	retry: () => void
	blocked: string | null
	liveURL: string | null
}) {
	const current = value?.data
	if (!current)
		return (
			<section
				className="card current-card"
				aria-labelledby="current-heading"
				aria-busy={busy}
			>
				<h2 id="current-heading">
					{busy ? '現在の作業' : '情報を取得できませんでした'}
				</h2>
				{busy ? (
					<>
						<p className="sr-only" role="status">
							読み込んでいます…
						</p>
						<Skeleton area="current" />
					</>
				) : (
					<>
						<p className="muted" role="alert">
							{blocked ??
								'記録が消えたわけではありません。少し待ってからお試しください。'}
						</p>
						<button
							className="button primary"
							type="button"
							onClick={retry}
							disabled={!!blocked}
						>
							再読み込み
						</button>
					</>
				)}
			</section>
		)
	const active = current.state === 'work' || current.state === 'break'
	const resting = current.state === 'break'
	const start = Date.parse(current.stateStartedAt ?? '')
	const end = Date.parse(current.expectedEndAt ?? '')
	const asOf = Date.parse(value?.asOf ?? '')
	const timeline =
		active &&
		Number.isFinite(start) &&
		Number.isFinite(end) &&
		Number.isFinite(asOf) &&
		end > start
	const progress = timeline
		? Math.min(100, Math.max(0, ((asOf - start) / (end - start)) * 100))
		: 0
	const timelinePosition = `calc(6px + (100% - 12px) * ${progress / 100})`
	const currentAsOf = value?.asOf && (
		<p className="jst-note">{timestamp(value.asOf)}時点</p>
	)
	return (
		<section
			className={`card current-card ${active ? (resting ? 'resting' : 'working') : 'empty'}`}
			aria-labelledby="current-heading"
		>
			<h2 id="current-heading" className="sr-only">
				現在の作業
			</h2>
			{active ? (
				<>
					<div className="seat-row">
						<span className="state-badge">
							<span aria-hidden="true" className="state-dot" />
							{resting ? '休憩中' : '作業中'}
						</span>
						{/* Botの返信と同じ呼び方。メンバー席は「VIP12番席」、通常席は「12番席」。 */}
						<span className="seat-location">
							{current.roomType === 'member' && 'VIP'}
							<strong>{current.seatNumber ?? '—'}</strong>番席
						</span>
					</div>
					<p className="task-label">いまの作業</p>
					<p className="task-name">
						{current.workName?.trim() ? current.workName : '作業名は未設定'}
					</p>
					<div className="time-panel">
						<div className="time-row">
							<div>
								<p>{resting ? '休憩開始' : '開始時刻'}</p>
								<strong>{time(current.stateStartedAt)}</strong>
							</div>
							<div>
								<p>{resting ? '休憩終了予定' : '自動退室予定'}</p>
								<strong>{time(current.expectedEndAt)}</strong>
							</div>
						</div>
						{timeline && (
							<>
								<div className="timeline" aria-hidden="true">
									<span className="timeline-track" />
									<span className="timeline-start" />
									<span className="timeline-end" />
									<span
										className="timeline-now"
										style={{ left: timelinePosition }}
									/>
								</div>
								{asOf > end && (
									<p className="overdue-note">
										{resting
											? '休憩の終了予定を過ぎています'
											: '自動退室予定を過ぎています'}
									</p>
								)}
							</>
						)}
						{currentAsOf}
					</div>
				</>
			) : (
				<>
					<p className="state-badge empty-badge">
						<span className="state-dot" aria-hidden="true" />
						{current.state === 'unregistered' ? '記録なし' : '未入室'}
					</p>
					<p className="empty-title">
						{current.state === 'unregistered'
							? 'まだ作業記録がありません'
							: '現在は入室していません'}
					</p>
					<p className="muted">
						入室・休憩・退室は、YouTubeライブチャットで操作します。
						{current.state === 'unregistered'
							? '「!in」で入室すると、作業時間がここに記録されます。'
							: '入室すると、ここに現在の作業が表示されます。'}
					</p>
					{current.state === 'unregistered' && (
						<p className="muted">
							使っているのに表示されないときは、右上のアイコンから、ログイン中のチャンネルを確認してください。
						</p>
					)}
					{currentAsOf}
				</>
			)}
			{value && <StaleNote value={value} sharedAsOf={value.asOf} />}
			<div className="hero-links current-links">
				{active && (
					<ExternalLink href={guideURL}>使い方・コマンド</ExternalLink>
				)}
				{liveURL && (
					<ExternalLink href={liveURL} primary={!active}>
						YouTubeライブを開く
					</ExternalLink>
				)}
				{!active && (
					<ExternalLink href={guideURL}>使い方・コマンド</ExternalLink>
				)}
			</div>
		</section>
	)
}

function workStatsAsOf(data: ViewData | null) {
	let newest: string | null = null
	for (const value of [
		...Object.values(data?.summary ?? {}),
		...(data?.recent ?? []),
	]) {
		const { asOf } = value
		if (asOf && (!newest || Date.parse(asOf) > Date.parse(newest)))
			newest = asOf
	}
	return newest
}

// 画面全体の「今日」。保持された古い入室状況が日付を巻き戻さないよう、
// 入室状況の時刻と全体のgeneratedAtのうち新しい方のJST日付を使う。
function viewDate(data: ViewData | null) {
	if (!data) return null
	const times = [data.current.asOf, data.generatedAt].filter(
		(value): value is string => !!value && Number.isFinite(Date.parse(value)),
	)
	if (times.length === 0) return null
	return jstDate(Math.max(...times.map((value) => Date.parse(value))))
}

function SummaryCard({
	data,
	busy,
	asOf,
	refresh,
	blocked,
	retained,
}: {
	data: ViewData | null
	busy: boolean
	asOf: string | null
	refresh: () => void
	blocked: string | null
	// 更新の失敗やオフラインで、前回の値を残している間。
	retained: boolean
}) {
	const labels = { today: '今日', week: '今週', lifetime: '累計' }
	// 入室状況だけが5分ごとに進むため、集計の時刻がずれたときだけ集計側に示す。
	const statsTime = asOf ? timestamp(asOf) : null
	// 集計が入室状況より古いときだけ。集計のほうが新しいときは更新で改善しない。
	const currentMs = Date.parse(data?.current.asOf ?? '')
	const lagging =
		statsTime !== null &&
		asOf !== null &&
		Number.isFinite(currentMs) &&
		Date.parse(asOf) < currentMs &&
		statsTime !== timestamp(data?.current.asOf ?? null)
	return (
		<section
			className="card summary-card"
			aria-labelledby="summary-heading"
			aria-busy={busy}
		>
			<h2 id="summary-heading">作業サマリー</h2>
			{busy && !data ? (
				<Skeleton area="summary" />
			) : (
				<dl>
					{(['today', 'week', 'lifetime'] as const).map((key) => {
						const value = data?.summary[key]
						const originalDate = value?.asOf ? jstDate(value.asOf) : null
						const currentDate = viewDate(data)
						// 残した値は、画面の基準日が端末の時計や最後の成功で止まっていても
						// 間違えないよう、値自身の日付で呼ぶ。
						const dated =
							!!originalDate && (retained || originalDate !== currentDate)
						return (
							<div className={`metric metric-${key}`} key={key}>
								<dt>
									<Icon name={key === 'lifetime' ? 'history' : 'calendar'} />
									{key === 'today' && originalDate && dated
										? `${shortDate(originalDate)}の作業時間`
										: key === 'week' && originalDate && dated
											? `${shortDate(mondayOf(originalDate))}（月）からの週`
											: labels[key]}
									{key === 'week' && !dated && <span>（月曜から）</span>}
								</dt>
								<dd>
									<DurationValue seconds={value?.data ?? null} />
								</dd>
								{value && <StaleNote value={value} sharedAsOf={asOf} />}
							</div>
						)
					})}
				</dl>
			)}
			<p className="jst-note summary-timezone">
				<Icon name="clock" />
				日本時間（JST） · 休憩を除く
			</p>
			{statsTime && (
				<p className="jst-note stats-as-of">
					{lagging ? `集計は${statsTime}時点` : `${statsTime}時点`}
					{lagging && (
						<button
							className="text-button"
							type="button"
							onClick={refresh}
							disabled={busy || !!blocked}
						>
							最新にする
						</button>
					)}
				</p>
			)}
		</section>
	)
}

function RecentCard({
	data,
	busy,
	asOf,
	retained,
}: {
	data: ViewData | null
	busy: boolean
	asOf: string | null
	retained: boolean
}) {
	const [selectedDate, setSelectedDate] = useState<string | null>(null)
	const days = (data?.recent ?? []).map((item) => ({
		...item,
		minutes: item.data === null ? null : Math.floor(item.data / 60),
	}))
	const selected =
		days.find((item) => item.date === selectedDate) ?? days.at(-1)
	const maxMinutes = Math.max(1, ...days.map((item) => item.minutes ?? 0))
	// 残した値の間は、画面の基準日が古いかもしれないので「今日」を示さない。
	const today = retained ? null : viewDate(data)
	return (
		<section
			className="card recent-card"
			aria-labelledby="recent-heading"
			aria-busy={busy}
		>
			<div className="chart-heading">
				<h2 id="recent-heading" aria-label="直近7日の作業時間">
					直近7日
				</h2>
				{days.length > 0 && (
					<p className="chart-range">
						{shortDate(days[0].date)}〜{shortDate(days[days.length - 1].date)}
					</p>
				)}
			</div>
			{days.length > 0 ? (
				<>
					<p className="selected-day" aria-live="polite">
						{selected && (
							<>
								<span className="selected-date">
									{dateLabel(selected.date, today)}
								</span>
								<strong>{formatWorkSeconds(selected.data)}</strong>
							</>
						)}
					</p>
					<fieldset className="bar-chart" aria-label="日別の作業時間">
						{days.map((item) => (
							<button
								className={`day-button ${item.date === today ? 'is-today' : ''}`}
								key={item.date}
								type="button"
								aria-pressed={item.date === selected?.date}
								aria-label={`${dateLabel(item.date, today)}: ${formatWorkSeconds(item.data)}`}
								onClick={() => setSelectedDate(item.date)}
								onFocus={() => setSelectedDate(item.date)}
							>
								<span className="bar-track" aria-hidden="true">
									{item.minutes === null ? (
										<span className="unknown-mark">—</span>
									) : (
										<span
											className="bar"
											style={{
												height:
													item.minutes === 0
														? '3px'
														: `calc(5px + (100% - 5px) * ${item.minutes / maxMinutes})`,
											}}
										/>
									)}
								</span>
								<span className="day-label">
									<span
										className={item.date === today ? 'today-label' : undefined}
									>
										{item.date === today ? '今日' : weekdayLabel(item.date)}
									</span>
									<span>{Number(item.date.slice(8))}日</span>
								</span>
							</button>
						))}
					</fieldset>
					{selected && <StaleNote value={selected} sharedAsOf={asOf} />}
				</>
			) : busy ? (
				<>
					<p className="sr-only" role="status">
						読み込んでいます…
					</p>
					<Skeleton area="recent" />
				</>
			) : (
				<p role="status">情報を取得できませんでした</p>
			)}
		</section>
	)
}

function AccountPanel({
	value,
	busy,
	close,
	logout,
}: {
	value: Retained<Account> | undefined
	busy: boolean
	close: () => void
	logout: () => void
}) {
	const account = value?.data ?? null
	const dialog = useRef<HTMLDialogElement>(null)
	useEffect(() => {
		dialog.current?.showModal()
	}, [])
	return (
		<dialog
			className="account-dialog account-panel"
			ref={dialog}
			onClose={close}
			onKeyDown={(event) => {
				if (event.key !== 'Tab') return
				const targets = [
					...event.currentTarget.querySelectorAll<HTMLElement>(
						'button:not([disabled]), a[href], [tabindex="0"]',
					),
				].filter((item) => item.getClientRects().length > 0)
				const first = targets[0]
				const last = targets.at(-1)
				if (!first || !last) {
					event.preventDefault()
					return
				}
				if (event.shiftKey && document.activeElement === first) {
					event.preventDefault()
					last.focus()
				} else if (!event.shiftKey && document.activeElement === last) {
					event.preventDefault()
					first.focus()
				}
			}}
			aria-labelledby="account-heading"
		>
			<h2 id="account-heading" className="sr-only">
				アカウント
			</h2>
			<div className="account-identity">
				<div className="account-avatar">
					<AccountAvatar url={account?.avatarUrl ?? null} />
				</div>
				<div className="account-identity-text">
					<p className="account-name">
						{account?.displayName ??
							(busy && !value
								? '読み込み中…'
								: 'チャンネル情報を取得できませんでした')}
					</p>
					{account?.handle && <p className="muted">{account.handle}</p>}
				</div>
				<button
					className="icon-button"
					type="button"
					onClick={() => dialog.current?.close()}
					aria-label="アカウントを閉じる"
				>
					×
				</button>
			</div>
			{value && <StaleNote value={value} />}
			<button
				className="button full-width account-logout"
				type="button"
				onClick={() => {
					dialog.current?.close()
					logout()
				}}
			>
				<Icon name="logout" />
				ログアウト
			</button>
			<Link className="manage-link account-manage-link" to="/mypage/account">
				<Icon name="settings" />
				アカウント管理
			</Link>
		</dialog>
	)
}

export function MyPageView({
	state,
	refresh,
	logout,
	cookieSettings,
	liveURL,
	retryWait = () => 0,
	months,
}: {
	state: MemoryState
	refresh: () => void
	logout: () => void
	cookieSettings: () => void
	liveURL: string | null
	// 更新を受け付けない429の待機の残り（ミリ秒）。待機がなければ0以下。
	retryWait?: () => number
	// 月の記録。機能が無効なら渡さない。
	months?: ReactNode
}) {
	const [panelOpen, setPanelOpen] = useState(false)
	const blocked = useRefreshBlock(retryWait)
	const retained = !!state.error || !!blocked
	const avatar = useRef<HTMLButtonElement>(null)
	const privateVisible = state.phase === 'authenticated'
	const data = privateVisible ? state.data : null
	const statsAsOf = workStatsAsOf(data)
	const account = data?.account.data ?? null
	const initialFailure = !data && !state.busy && !!state.error
	// 最初の取得は、この画面を描画した後のエフェクトで始まる。それまでは失敗ではなく読み込み中とする。
	// 描画後も始まらないとき（前の失敗からの待機中など）は、読み込み中のまま止めずに再読み込みを出す。
	const [mounted, setMounted] = useState(false)
	useEffect(() => setMounted(true), [])
	const loading = state.busy || (!mounted && !data && !state.error && !blocked)
	// 「更新」を押した人にだけ、読み上げで経過を知らせる。定期の更新では知らせない。
	// 失敗の知らせは、下の「更新できませんでした」の案内が受け持つ。
	const [manual, setManual] = useState<
		'idle' | 'requested' | 'running' | 'done'
	>('idle')
	useEffect(() => {
		// 受け付けられた更新は、押した処理の中で取得中になる。ならなければ受け付けられなかった
		// ものとして捨て、後の定期の更新と取り違えない。
		if (manual === 'requested') setManual(state.busy ? 'running' : 'idle')
		else if (manual === 'running' && !state.busy)
			setManual(state.error ? 'idle' : 'done')
		else if (manual === 'done' && state.busy) setManual('idle')
	}, [manual, state.busy, state.error])
	const refreshNote =
		manual === 'running'
			? '更新しています…'
			: manual === 'done'
				? '更新しました。'
				: ''
	const closePanel = () => {
		setPanelOpen(false)
		avatar.current?.focus()
	}
	useEffect(() => {
		if (state.phase !== 'authenticated') setPanelOpen(false)
	}, [state.phase])
	return (
		<div className="app-shell">
			<a className="skip-link" href="#main-content">
				本文へ移動
			</a>
			<SiteHeader main>
				{privateVisible && (
					<button
						className="refresh-button"
						type="button"
						// 更新中もフォーカスを失わないよう、disabledではなくaria-disabledを使う。
						onClick={() => {
							if (state.busy) return
							setManual('requested')
							refresh()
						}}
						disabled={!!blocked}
						aria-disabled={state.busy}
						aria-label="最新の情報に更新"
					>
						<Icon name="refresh" />
						{state.busy ? '更新中…' : '更新'}
					</button>
				)}
				{privateVisible && (
					<span className="sr-only" role="status">
						{refreshNote}
					</span>
				)}
				<button
					type="button"
					ref={avatar}
					className="avatar-button"
					onClick={() => setPanelOpen(true)}
					disabled={!privateVisible}
					aria-label="アカウントを開く"
					aria-haspopup="dialog"
				>
					<AccountAvatar url={account?.avatarUrl ?? null} />
				</button>
			</SiteHeader>
			<main id="main-content" className="main-content" tabIndex={-1}>
				{privateVisible ? (
					<>
						<p className="greeting">おかえりなさい。</p>
						{data && (state.error || blocked) && (
							<div className="notice" role="status">
								<p>{blocked ?? '最新の情報に更新できませんでした。'}</p>
								{state.error && (
									<button
										className="button"
										type="button"
										onClick={refresh}
										disabled={state.busy || !!blocked}
									>
										再試行
									</button>
								)}
							</div>
						)}
						<div
							className={`mypage-grid${initialFailure ? ' initial-failure' : ''}`}
						>
							<CurrentCard
								value={data?.current}
								busy={loading}
								retry={refresh}
								blocked={blocked}
								liveURL={liveURL}
							/>
							{!initialFailure && (
								<>
									<SummaryCard
										data={data}
										busy={loading}
										asOf={statsAsOf}
										refresh={refresh}
										blocked={blocked}
										retained={retained}
									/>
									<RecentCard
										data={data}
										busy={loading}
										asOf={statsAsOf}
										retained={retained}
									/>
									{data && months}
								</>
							)}
						</div>
					</>
				) : (
					<div className="card">
						<p role="status">
							{state.phase === 'bootstrapping'
								? 'ログイン状態を確認しています…'
								: state.phase === 'signing-out'
									? 'ログアウトしています…'
									: 'ログアウトしました。'}
						</p>
						{state.error === 'LOGOUT_FAILED' && (
							<>
								<p>
									ログアウトを完了できませんでした。もう一度お試しください。
								</p>
								<button className="button" type="button" onClick={logout}>
									ログアウトを再試行
								</button>
							</>
						)}
					</div>
				)}
			</main>
			<footer className="site-footer">
				<ExternalLink href={guideURL}>使い方</ExternalLink>
				<Link to="/privacy">プライバシー</Link>
				<Link to="/terms">利用規約</Link>
				<button type="button" onClick={cookieSettings}>
					Cookie設定
				</button>
				<Link to="/contact">お問い合わせ</Link>
			</footer>
			{panelOpen && privateVisible && (
				<AccountPanel
					value={data?.account}
					busy={state.busy}
					close={closePanel}
					logout={logout}
				/>
			)}
		</div>
	)
}
