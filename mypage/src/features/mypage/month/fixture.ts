import type { MonthDay, MonthHistory, MonthSegment } from './contract'
import { daysInMonth } from './contract'

// テストと開発用の表示確認で使う、架空の月の記録。合計・来た日・作業名は区間から計算し、食い違わせない。
type Row = [start: string, end: string, name: string | null]

export function syntheticMonth(
	month: string,
	rows: Record<number, Row[]>,
	options: { currentMonth?: string; asOf?: string } = {},
): MonthHistory {
	const currentMonth = options.currentMonth ?? month
	const generatedAt = options.asOf ?? `${currentMonth}-28T03:00:00Z`
	const asOfDate = new Date(Date.parse(generatedAt) + 9 * 3_600_000)
	const count =
		month === currentMonth ? asOfDate.getUTCDate() : daysInMonth(month)
	const names = new Map<string, number>()
	const days = Array.from({ length: count }, (_, index): MonthDay => {
		const date = `${month}-${String(index + 1).padStart(2, '0')}`
		const at = (time: string) =>
			new Date(
				Date.parse(`${date}T00:00:00+09:00`) +
					(Number(time.slice(0, 2)) * 60 + Number(time.slice(3))) * 60_000,
			).toISOString()
		const segments = (rows[index + 1] ?? []).map(
			([start, end, name]): MonthSegment => {
				const startedAt = at(start)
				const endedAt = end === 'now' ? generatedAt : at(end)
				return {
					type: name === null ? 'break' : 'work',
					startedAt,
					endedAt,
					workName: name,
					durationSec: (Date.parse(endedAt) - Date.parse(startedAt)) / 1000,
					continuesFromPreviousDay: start === '00:00',
					continuesToNextDay: end === '24:00',
					ongoing: end === 'now',
				}
			},
		)
		let workSec = 0
		for (const { workName, durationSec } of segments) {
			if (workName === null) continue
			workSec += durationSec
			names.set(workName, (names.get(workName) ?? 0) + durationSec)
		}
		return {
			date,
			availability: 'available',
			reasonCode: null,
			workSec,
			segments,
		}
	})
	return {
		generatedAt,
		timezone: 'Asia/Tokyo',
		month,
		currentMonth,
		firstMonth: '2026-03',
		availability: 'available',
		reasonCode: null,
		total: {
			availability: 'available',
			reasonCode: null,
			workSec: [...names.values()].reduce((sum, value) => sum + value, 0),
		},
		activeDays: days.filter((day) => day.segments.length > 0).length,
		workNames: [...names]
			.map(([name, workSec]) => ({ name, workSec }))
			.sort((a, b) => b.workSec - a.workSec),
		days,
	}
}
