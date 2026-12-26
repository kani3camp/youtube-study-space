import { type KeyboardEvent, useId, useRef } from 'react'
import { formatShortDuration } from '../../../lib/format'
import { dateLabel } from '../view'
import { daysInMonth, type MonthDay } from './contract'

const WEEKDAYS = ['月', '火', '水', '木', '金', '土', '日']

// 濃さの段階。作業が0分でも、休憩などの記録があれば1段目にする。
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

export function Calendar({
	month,
	days,
	selected,
	today,
	labelledBy,
	select,
}: {
	month: string
	days: MonthDay[]
	selected: string
	today: string | null
	labelledBy: string
	select: (date: string) => void
}) {
	const grid = useRef<HTMLTableElement>(null)
	const hint = useId()
	const total = daysInMonth(month)
	// 月曜始まり。日付だけの計算なので、UTCの0時で曜日を求める。
	const lead = (new Date(`${month}-01T00:00:00Z`).getUTCDay() + 6) % 7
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
			End: Math.min(days.length, number + 6 - column),
		}[event.key]
		if (target === undefined) return
		event.preventDefault()
		const day = days[target - 1]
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
							const day = days[number - 1]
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

export function Legend({ unknown }: { unknown: boolean }) {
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
