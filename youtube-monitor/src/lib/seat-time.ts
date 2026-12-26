import type { Seat } from '../types/api'

/** 入室から退室予定までのうち、過ぎた時間の割合（0〜1） */
export const getElapsedRatio = (
	enteredAtMs: number,
	untilMs: number,
	nowMs: number,
): number => {
	if (nowMs >= untilMs) {
		return 1
	}
	if (nowMs <= enteredAtMs) {
		return 0
	}
	return (nowMs - enteredAtMs) / (untilMs - enteredAtMs)
}

const MINUTE_MS = 60_000

/**
 * 席に出す経過・残り時間。空席では0にする。
 * 読めない時刻から決まる値は、誤った時間を見せないよう null にする。
 */
export const getSeatTimes = (
	seat: Pick<Seat, 'entered_at' | 'until'> | undefined,
	nowMs: number,
) => {
	if (seat === undefined) {
		return {
			minutesElapsed: 0,
			hoursElapsed: 0,
			minutesRemaining: 0,
			hoursRemaining: 0,
			elapsedRatio: 0,
		}
	}
	const enteredAtMs = seat.entered_at?.toMillis() ?? null
	const untilMs = seat.until?.toMillis() ?? null
	const minutesElapsed =
		enteredAtMs === null ? null : Math.floor((nowMs - enteredAtMs) / MINUTE_MS)
	const minutesRemaining =
		untilMs === null ? null : Math.floor((untilMs - nowMs) / MINUTE_MS)
	return {
		minutesElapsed,
		hoursElapsed: Math.floor((minutesElapsed ?? 0) / 60),
		minutesRemaining,
		hoursRemaining: Math.floor((minutesRemaining ?? 0) / 60),
		elapsedRatio:
			enteredAtMs === null || untilMs === null
				? null
				: getElapsedRatio(enteredAtMs, untilMs, nowMs),
	}
}
