import { useEffect, useRef, useState } from 'react'

type RotationState<T> = {
	/** 表示中の項目。まだ1件もなければ null */
	item: T | null
	index: number
	isFadingOut: boolean
}

type Rotation<T> = {
	item: T | null
	isVisible: boolean
}

const showing = <T>(items: readonly T[], index: number): RotationState<T> => ({
	item: items[index] ?? null,
	index,
	isFadingOut: false,
})

/**
 * 項目を1つずつ holdMs の間表示し、fadeMs かけて消してから次へ移る。
 * 表示中に items が変わっても、その項目の表示が終わるまでは差し替えない。
 * 空だったところに届いたときだけ、すぐに表示する。
 * items の要素は、内容が同じなら同じものとして isSame で比べ、表示中のものを返し続ける。
 */
export const useRotatingItem = <T>(
	items: readonly T[],
	isSame: (a: T, b: T) => boolean,
	{ holdMs, fadeMs }: { holdMs: number; fadeMs: number },
): Rotation<T> => {
	const [state, setState] = useState(() => showing(items, 0))
	const latestRef = useRef({ items, isSame })
	useEffect(() => {
		latestRef.current = { items, isSame }
	}, [items, isSame])

	if (state.item === null && items.length > 0) {
		setState(showing(items, 0))
	}

	useEffect(() => {
		if (state.item === null) {
			return
		}
		const advance = (current: RotationState<T>): RotationState<T> => {
			const { items: latest, isSame: same } = latestRef.current
			const nextIndex =
				latest.length > 0 ? (current.index + 1) % latest.length : 0
			const next = showing(latest, nextIndex)
			if (
				!current.isFadingOut &&
				!(
					next.item !== null &&
					current.item !== null &&
					same(next.item, current.item)
				)
			) {
				return { ...current, isFadingOut: true }
			}
			// 内容が同じなら、表示中のものを渡し続けて測り直しを起こさない。
			return current.isFadingOut || current.item === null
				? next
				: { ...next, item: current.item }
		}
		const timeoutId = window.setTimeout(
			() => setState(advance),
			state.isFadingOut ? fadeMs : holdMs,
		)
		return () => window.clearTimeout(timeoutId)
	}, [state, holdMs, fadeMs])

	return { item: state.item, isVisible: !state.isFadingOut }
}
