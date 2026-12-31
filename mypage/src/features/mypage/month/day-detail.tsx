import { useId } from 'react'
import { formatShortDuration } from '../../../lib/format'
import { dayHeading } from '../view'
import type { MonthDay, MonthSegment } from './contract'

const clock = new Intl.DateTimeFormat('ja-JP', {
	timeZone: 'Asia/Tokyo',
	hour: '2-digit',
	minute: '2-digit',
	hourCycle: 'h23',
})

function workNameLabel(name: string) {
	return name.trim() ? name : '作業名は未設定'
}

function SegmentItem({ segment }: { segment: MonthSegment }) {
	const rest = segment.type === 'break'
	const end = segment.continuesToNextDay
		? '24:00'
		: clock.format(new Date(segment.endedAt))
	const notes = [
		segment.continuesFromPreviousDay && '前日から',
		segment.continuesToNextDay && '翌日へ',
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
				{segment.ongoing && (
					<span className="sr-only">（{rest ? '休憩中' : '作業中'}）</span>
				)}
			</span>
			<span className="segment-duration">
				{formatShortDuration(segment.durationSec)}
			</span>
		</li>
	)
}

export function DayDetail({
	day,
	today,
}: {
	day: MonthDay
	today: string | null
}) {
	const heading = useId()
	return (
		<section className="month-detail" aria-labelledby={heading}>
			<h3 className="month-detail-heading" id={heading}>
				<span>{dayHeading(day.date, today)}</span>{' '}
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
