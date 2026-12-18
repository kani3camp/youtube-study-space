import type { ClockTime, RoomScene } from '../types/room-layout'

const MINUTES_PER_DAY = 24 * 60

/** 使い始める何分前から画像を読み込んでおくか */
const PRELOAD_MINUTES = 5

/** ある時刻の部屋の見え方。from の上に、to を ratio（0〜1）の濃さで重ねる。 */
export type DaylightView = {
	from: string
	to: string
	ratio: number
	/** 席の灯りの濃さ（0〜1）。0 の間は灯りを見せない。 */
	lampLevel: number
}

export const toMinuteOfDay = (time: ClockTime): number => {
	const [hours, minutes] = time.split(':').map(Number)
	return hours * 60 + minutes
}

/** 0時をまたいで、from から to まで進むのにかかる分数 */
const minutesBetween = (from: number, to: number): number =>
	(to - from + MINUTES_PER_DAY) % MINUTES_PER_DAY

/** 始まりと終わりがなだらかな 0 → 1 の変化 */
const smoothStep = (progress: number): number => {
	const t = Math.min(1, Math.max(0, progress))
	return t * t * (3 - 2 * t)
}

/** range の初めで 0、終わりで 1 */
const progressIn = (
	[startsAt, endsAt]: readonly [ClockTime, ClockTime],
	minuteOfDay: number,
): number => {
	const start = toMinuteOfDay(startsAt)
	return smoothStep((minuteOfDay - start) / (toMinuteOfDay(endsAt) - start))
}

/** 夕方にともり始めてから、翌朝に消えるまでの、席の灯りの濃さ */
const getLampLevel = (
	{ on, off }: RoomScene['lamps'],
	minuteOfDay: number,
): number =>
	Math.max(progressIn(on, minuteOfDay), 1 - progressIn(off, minuteOfDay))

/** 最初の絵より早い時刻は -1。前の日の最後の絵から続いている。 */
const findFrameIndex = (
	frames: RoomScene['frames'],
	minuteOfDay: number,
): number => frames.findLastIndex(({ at }) => toMinuteOfDay(at) <= minuteOfDay)

export const getDaylightView = (
	{ frames, lamps }: RoomScene,
	minuteOfDay: number,
): DaylightView => {
	const lampLevel = getLampLevel(lamps, minuteOfDay)
	const index = findFrameIndex(frames, minuteOfDay)
	const from = frames.at(index)
	const to = frames[(index + 1) % frames.length]
	if (!from || from.image === to.image) {
		return { from: to.image, to: to.image, ratio: 0, lampLevel }
	}
	const start = toMinuteOfDay(from.at)
	return {
		from: from.image,
		to: to.image,
		ratio:
			minutesBetween(start, minuteOfDay) /
			minutesBetween(start, toMinuteOfDay(to.at)),
		lampLevel,
	}
}

/** もうすぐ使う画像。次の絵と席の灯りを、使い始める前に読み込むために使う。 */
export const getUpcomingDaylightView = (
	scene: RoomScene,
	minuteOfDay: number,
): DaylightView =>
	getDaylightView(scene, (minuteOfDay + PRELOAD_MINUTES) % MINUTES_PER_DAY)

/** 前後2枚をどちらも読み込めないときに代わりにする絵。さらに前と後の1枚ずつ。 */
export const getSubstituteImages = (
	scene: RoomScene,
	minuteOfDay: number,
): string[] => {
	const { from, to } = getDaylightView(scene, minuteOfDay)
	const index = findFrameIndex(scene.frames, minuteOfDay)
	const images = [
		...scene.frames.slice(index + 1),
		...scene.frames.slice(0, index + 1),
	]
		.map(({ image }) => image)
		.filter((image) => image !== from && image !== to)
	return [...new Set([...images.slice(-1), ...images.slice(0, 1)])]
}
