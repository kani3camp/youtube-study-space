import { hasOnlyReason, isInstant, isMetric, objectValue } from '../client'
import type { Metric, ReasonCode } from '../contract'
import { RequestError } from '../memory'

export type MonthSegment = {
	type: 'work' | 'break'
	startedAt: string
	endedAt: string
	// 休憩ではnull。作業名を付けていない作業では空文字。
	workName: string | null
	durationSec: number
	continuesFromPreviousDay: boolean
	continuesToNextDay: boolean
	ongoing: boolean
}
export type MonthDay = Metric & { date: string; segments: MonthSegment[] }
export type MonthHistory = {
	generatedAt: string
	timezone: 'Asia/Tokyo'
	month: string
	currentMonth: string
	firstMonth: string
	availability: 'available' | 'partial' | 'unavailable'
	reasonCode: ReasonCode | null
	total: Metric
	activeDays: number | null
	workNames: { name: string; workSec: number }[]
	// 月初から集計時点の日まで。まだ来ていない日は含まない。
	days: MonthDay[]
}

const MONTH = /^\d{4}-(0[1-9]|1[0-2])$/
export function shiftMonth(month: string, by: number) {
	const date = new Date(`${month}-01T00:00:00Z`)
	date.setUTCMonth(date.getUTCMonth() + by)
	return date.toISOString().slice(0, 7)
}
export function daysInMonth(month: string) {
	return new Date(
		Date.parse(`${shiftMonth(month, 1)}-01T00:00:00Z`) - 86_400_000,
	).getUTCDate()
}

function isMonth(value: unknown): value is string {
	return typeof value === 'string' && MONTH.test(value)
}
function isCount(value: unknown): value is number {
	return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0
}
function isSegment(value: unknown) {
	const v = objectValue(value)
	return (
		!!v &&
		(v.type === 'work'
			? typeof v.workName === 'string'
			: v.type === 'break' && v.workName === null) &&
		isInstant(v.startedAt) &&
		isInstant(v.endedAt) &&
		isCount(v.durationSec) &&
		[v.continuesFromPreviousDay, v.continuesToNextDay, v.ongoing].every(
			(flag) => typeof flag === 'boolean',
		)
	)
}
function isDay(value: unknown, date: string) {
	const v = objectValue(value)
	return (
		!!v &&
		v.date === date &&
		isMetric(v) &&
		Array.isArray(v.segments) &&
		v.segments.every(isSegment)
	)
}
function isNameTotal(value: unknown) {
	const v = objectValue(value)
	return !!v && typeof v.name === 'string' && isCount(v.workSec)
}

// 形の違う応答は、0や空の月に見せず取得不能として扱う。
export function parseMonth(
	value: unknown,
	requested: string | null,
): MonthHistory {
	const v = objectValue(value)
	const total = objectValue(v?.total)
	if (
		!v ||
		!isInstant(v.generatedAt) ||
		v.timezone !== 'Asia/Tokyo' ||
		!isMonth(v.month) ||
		!isMonth(v.currentMonth) ||
		!isMonth(v.firstMonth) ||
		v.month !== (requested ?? v.currentMonth) ||
		!(v.availability === 'available'
			? v.reasonCode === null
			: ['partial', 'unavailable'].includes(String(v.availability)) &&
				hasOnlyReason(v.reasonCode)) ||
		!isMetric(total) ||
		// 一部の日が欠けた月で、合計や来た日数を出さない。
		(v.availability === 'available') !==
			(total?.availability === 'available') ||
		(total?.availability === 'available'
			? !isCount(v.activeDays)
			: v.activeDays !== null) ||
		!Array.isArray(v.workNames) ||
		!v.workNames.every(isNameTotal) ||
		!Array.isArray(v.days) ||
		v.days.length < 1 ||
		v.days.length > daysInMonth(v.month) ||
		!v.days.every((day, index) =>
			isDay(day, `${v.month}-${String(index + 1).padStart(2, '0')}`),
		)
	)
		throw new RequestError(503, 'TEMPORARY_UNAVAILABLE')
	return value as MonthHistory
}
