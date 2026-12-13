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
