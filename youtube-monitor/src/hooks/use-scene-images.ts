import { useCallback, useEffect, useState } from 'react'
import type { SeatLight } from '../types/room-layout'

/** 画像の読み込みの結果。まだ決まっていない画像は含めない。 */
export type ImageResult = 'loaded' | 'failed'

/**
 * 読み込めなかった画像ごとの、続けて失敗した回数と、次に読み込んでよい時刻
 * （performance.now()）。読み込めた画像は除く。
 */
export type ImageFailures = Map<
	string,
	{ numFailures: number; retryAt: number }
>

/**
 * ともす席の灯りを待つ上限。過ぎたら、読み込めた分だけで部屋を出す。
 * 部屋の表示時間（最短5秒）より短くし、次のページは表示する前に待ち終わるようにする。
 */
export const LIGHT_WAIT_LIMIT_MS = 4_000

export type SceneImages = {
	/** 同じ部屋の絵かを見分ける値。変わったら、読み込みの結果をすべて捨てる。 */
	key: string
	/** 部屋を出すために、すべて読み込めている必要のある絵 */
	backgrounds: string[]
	/** 使う席の灯り */
	seatLights: SeatLight[]
	/** ほかに開いておく絵。先に読み込む絵と、入れ替わるまで見せている前の絵。 */
	otherImages?: string[]
}

type ImagesState = {
	key: string
	results: ReadonlyMap<string, ImageResult>
	/** 灯りを待つ上限を過ぎたか */
	isWaitOver: boolean
	/** 部屋を画面に出した後か */
	isShown: boolean
}

const initialState = (key: string): ImagesState => ({
	key,
	results: new Map(),
	isWaitOver: false,
	isShown: false,
})

/**
 * 3Dで描いた部屋の絵の準備状態を決める。背景・灯り・空席の色は、どれもこの値に従う。
 *
 * 背景の絵と、ともす席（litSeatIds）の灯りがそろってから準備完了とし、部屋を一度に出す。
 * 読み込めなかった灯りと、上限を過ぎても届かない灯りは待たない。読み込みは続け、
 * 届いた灯りは後からつける。画面に出した後にともす席が増えても、その灯りは待たない。
 */
export const useSceneImages = (
	/** 使わない間は undefined */
	scene: SceneImages | undefined,
	display: boolean,
	litSeatIds: ReadonlySet<number>,
) => {
	const key = scene?.key ?? ''
	const [storedState, setState] = useState(() => initialState(key))
	let state = storedState.key === key ? storedState : initialState(key)
	// ページが一周するたびに読み込み直しの間隔が最初へ戻らないよう、画像が対象から
	// 外れても残す。描画には使わない。
	const [failures] = useState<ImageFailures>(() => new Map())

	// 使い終えた絵の結果は捨てる。次に使うときは、読み込み直しを待つ。
	const images = new Set([
		...(scene?.backgrounds ?? []),
		...(scene?.otherImages ?? []),
		...(scene?.seatLights ?? []).map(({ image }) => image),
	])
	if ([...state.results.keys()].some((image) => !images.has(image))) {
		state = {
			...state,
			results: new Map(
				[...state.results].filter(([image]) => images.has(image)),
			),
		}
	}

	const isLightWaitOver =
		state.isShown ||
		state.isWaitOver ||
		!scene?.seatLights.some(
			({ seat_id, image }) =>
				litSeatIds.has(seat_id) && !state.results.has(image),
		)
	const isReady =
		isLightWaitOver &&
		(scene?.backgrounds.every(
			(image) => state.results.get(image) === 'loaded',
		) ??
			false)
	const hasFailed =
		scene?.backgrounds.some((image) => state.results.get(image) === 'failed') ??
		false

	const isShown = display && isReady
	if (state !== storedState || state.isShown !== isShown) {
		setState({ ...state, isShown })
	}

	useEffect(() => {
		if (key === '') {
			return
		}
		const timeoutId = window.setTimeout(
			() =>
				setState((current) =>
					current.key === key ? { ...current, isWaitOver: true } : current,
				),
			LIGHT_WAIT_LIMIT_MS,
		)
		return () => window.clearTimeout(timeoutId)
	}, [key])

	const onSettle = useCallback(
		(image: string, result: ImageResult) =>
			setState((current) =>
				current.key === key
					? {
							...current,
							results: new Map(current.results).set(image, result),
						}
					: current,
			),
		[key],
	)

	return {
		isReady,
		hasFailed,
		isLightWaitOver,
		results: state.results,
		failures,
		onSettle,
	}
}

/** 部屋の絵を描く部品へ渡す、読み込みの状態 */
export type SceneImagesState = Pick<
	ReturnType<typeof useSceneImages>,
	'isReady' | 'results' | 'failures' | 'onSettle'
>
