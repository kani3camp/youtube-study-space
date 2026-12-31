export function formatWorkSeconds(workSec: number | null): string {
	if (workSec === null) return '取得できません'
	const minutes = Math.floor(workSec / 60)
	if (minutes < 60) return `${minutes}分`
	return `${Math.floor(minutes / 60)}時間${minutes % 60}分`
}

// 一覧やカレンダーで使う短い形。1分に満たない記録を、記録なしの0分と区別する。
export function formatShortDuration(workSec: number | null): string {
	if (workSec === null) return '取得できません'
	if (workSec > 0 && workSec < 60) return '1分未満'
	const minutes = Math.floor(workSec / 60)
	if (minutes < 60) return `${minutes}分`
	return `${Math.floor(minutes / 60)}時間${minutes % 60 ? `${minutes % 60}分` : ''}`
}
