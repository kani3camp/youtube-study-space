import { useEffect, useState } from 'react'
import {
	isSameMenuCatalog,
	type MenuCatalog,
	parseMenuCatalogWire,
} from '../lib/menu-catalog'
import type { MenuSourceState } from '../lib/menu-view'

export const MENU_CATALOG_ENDPOINT = '/api/menu-catalog'
/** 一覧を読み直す間隔。数十 KB なので、変更の有無を聞く仕組みは持たない。 */
export const MENU_CATALOG_REFRESH_MS = 60_000
/** まだ一度も一覧を読めていない間の再試行の間隔。 */
export const MENU_CATALOG_RETRY_MS = 15_000
/** 1回の問い合わせの上限。応答が来なくても、次の問い合わせを止めない。 */
export const MENU_CATALOG_REQUEST_TIMEOUT_MS = 15_000

type Response =
	| { configured: false }
	| { configured: true; catalog: MenuCatalog | undefined }

/** サーバーの応答を検査する。形が違えば undefined（今の状態を変えない）。取得先の URL は含まれない。 */
const readResponse = (json: unknown): Response | undefined => {
	if (typeof json !== 'object' || json === null) {
		return undefined
	}
	const { configured, catalog } = json as Record<string, unknown>
	if (configured === false) {
		return { configured: false }
	}
	if (configured !== true) {
		return undefined
	}
	if (catalog === null || catalog === undefined) {
		return { configured: true, catalog: undefined }
	}
	// 一覧は全体を受け入れるか全体を捨てるか。壊れていれば、最後に読めた一覧を使い続ける。
	const parsed = parseMenuCatalogWire(catalog)
	return { configured: true, catalog: parsed.ok ? parsed.catalog : undefined }
}

const apply = (
	previous: MenuSourceState,
	response: Response,
): MenuSourceState => {
	if (!response.configured) {
		return { mode: 'firestore' }
	}
	const before = previous.mode === 'catalog' ? previous.catalog : undefined
	if (!response.catalog) {
		return before === undefined
			? previous
			: { mode: 'catalog', catalog: before }
	}
	// 内容が同じなら同じ状態を返し、60秒ごとの読み直しで画面の再計算を起こさない。
	if (before && isSameMenuCatalog(before, response.catalog)) {
		return previous
	}
	return { mode: 'catalog', catalog: response.catalog }
}

/**
 * 注文メニューの取得元。`configured` はサーバーが配信画面を返すときに決めた、一覧の取得先の有無。
 *
 * - 未設定: 何も取得せず、今までどおり Firestore の `menu` を使う。一覧の API の状態には左右されない。
 * - 設定あり: 最初から一覧を使い、60秒ごとに自分のサーバー経由で読み直す。読めるまでは、メニュー欄と席の絵だけが空
 *   （Firestore の番号を一時的にも出さない）で、部屋・席・時計・席数制御には影響しない。
 *   失敗しても例外にせず、最後に読めた一覧を使い続ける。
 */
export const useMenuCatalog = (configured: boolean): MenuSourceState => {
	const [state, setState] = useState<MenuSourceState>(
		configured
			? { mode: 'catalog', catalog: undefined }
			: { mode: 'firestore' },
	)

	useEffect(() => {
		if (!configured) {
			return
		}
		let stopped = false
		let timer: ReturnType<typeof setTimeout> | undefined
		let controller: AbortController | undefined
		let current: MenuSourceState = { mode: 'catalog', catalog: undefined }

		const poll = async () => {
			controller = new AbortController()
			const requestController = controller
			const abortTimer = setTimeout(
				() => requestController.abort(),
				MENU_CATALOG_REQUEST_TIMEOUT_MS,
			)
			try {
				const response = await fetch(MENU_CATALOG_ENDPOINT, {
					cache: 'no-store',
					signal: requestController.signal,
				})
				if (response.ok) {
					const parsed = readResponse(await response.json())
					if (parsed && !stopped) {
						const next = apply(current, parsed)
						if (next !== current) {
							current = next
							setState(next)
						}
					}
				}
			} catch {
				// 取得の失敗は、最後に読めた一覧のままにする。原因の文面は画面にもログにも出さない。
			} finally {
				clearTimeout(abortTimer)
			}
			if (stopped || current.mode === 'firestore') {
				return
			}
			const loaded = current.mode === 'catalog' && current.catalog
			timer = setTimeout(
				() => void poll(),
				loaded ? MENU_CATALOG_REFRESH_MS : MENU_CATALOG_RETRY_MS,
			)
		}
		void poll()

		return () => {
			stopped = true
			clearTimeout(timer)
			controller?.abort()
		}
	}, [configured])

	return state
}
