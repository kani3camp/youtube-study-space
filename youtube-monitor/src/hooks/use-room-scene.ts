import { useState } from 'react'
import {
	type DaylightView,
	getDaylightView,
	getSubstituteImages,
	getUpcomingDaylightView,
} from '../lib/daylight'
import type { RoomScene } from '../types/room-layout'
import { useSceneImages } from './use-scene-images'

const isSameView = (a?: DaylightView, b?: DaylightView): boolean =>
	a?.from === b?.from &&
	a?.to === b?.to &&
	a?.ratio === b?.ratio &&
	a?.lampLevel === b?.lampLevel

type StoredView = {
	key: string
	/** 最後に見せた絵 */
	view?: DaylightView
	/** 時刻の前後2枚がどちらも読み込めず、代わりの絵も開いているか */
	opensSubstitutes: boolean
}

/**
 * 3Dで描いた部屋の、いま見せる絵を決める。
 *
 * その時刻の絵がそろうまでは前に見せていた絵を出し続け、違う時刻の絵を途中に挟まない。
 * 読み込めない絵があるときは、前後2枚の残りの1枚、さらに前か後の絵の順に、読み込めたと
 * 分かった1枚で代える。それまでは前の絵のままにし、読み込み直しが済めば元に戻す。
 * 見せられる絵が1枚もない間だけ、view は undefined になる。
 */
export const useRoomScene = (
	/** 表示中でも次のページでもない間は undefined */
	scene: RoomScene | undefined,
	minuteOfDay: number | undefined,
	display: boolean,
	occupiedSeatIds: ReadonlySet<number>,
) => {
	const isUsed = scene !== undefined && minuteOfDay !== undefined
	const target = isUsed ? getDaylightView(scene, minuteOfDay) : undefined
	const upcoming = isUsed
		? getUpcomingDaylightView(scene, minuteOfDay)
		: undefined
	const key = scene?.frames.map(({ image }) => image).join('\n') ?? ''

	const [stored, setStored] = useState<StoredView>({
		key,
		opensSubstitutes: false,
	})
	const isSameRoom = stored.key === key && isUsed
	const previous = isSameRoom ? stored.view : undefined
	const substitutes =
		isSameRoom && stored.opensSubstitutes
			? getSubstituteImages(scene, minuteOfDay)
			: []

	// 灯りは大きいため、ともる時間帯の分だけを持つ。
	const seatLights =
		scene &&
		[previous, target, upcoming].some((view) => view && view.lampLevel > 0)
			? scene.seat_lights
			: []
	const images = useSceneImages(
		target && upcoming
			? {
					key,
					backgrounds:
						target.ratio > 0 ? [target.from, target.to] : [target.from],
					// 前の絵も出している間は結果を残し、その時刻に戻ったらすぐ使えるようにする。
					otherImages: [
						target.to,
						upcoming.to,
						...(previous ? [previous.from, previous.to] : []),
						...substitutes,
					],
					seatLights,
				}
			: undefined,
		display,
		occupiedSeatIds,
	)

	const getView = (): DaylightView | undefined => {
		if (!target || images.isReady) {
			return target
		}
		if (!images.hasFailed || !images.isLightWaitOver) {
			return previous
		}
		const substitute = [target.from, target.to, ...substitutes].find(
			(image) => images.results.get(image) === 'loaded',
		)
		return substitute
			? {
					from: substitute,
					to: substitute,
					ratio: 0,
					lampLevel: target.lampLevel,
				}
			: previous
	}
	const view = getView()
	const opensSubstitutes =
		target !== undefined &&
		[target.from, target.to].every(
			(image) => images.results.get(image) === 'failed',
		)
	if (
		stored.key !== key ||
		!isSameView(stored.view, view) ||
		stored.opensSubstitutes !== opensSubstitutes
	) {
		setStored({ key, view, opensSubstitutes })
	}

	return {
		view,
		/** 読み込む絵。下に敷く順に並べ、見せない絵を後に置く。 */
		frames: [
			...new Set(
				[
					view?.from,
					view?.to,
					target?.from,
					target?.to,
					upcoming?.to,
					...substitutes,
				].filter((image) => image !== undefined),
			),
		],
		seatLights,
		// 代わりの絵を出している間も、席の灯りは入退室に合わせてつく・消える。
		images: { ...images, isReady: view !== undefined },
	}
}
