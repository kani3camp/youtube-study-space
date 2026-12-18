/**
 * 注文メニューの一覧（menu.json）を、サーバー側で公開 URL から取得して保持する。
 *
 * - 取得先は環境変数 `MENU_CATALOG_URL`（サーバー専用。`NEXT_PUBLIC_` にしない）だけで、
 *   リクエストの内容では変えられない。URL もその一部も、エラーやログや応答に含めない。
 * - 別の場所へ飛ばされた先の内容は受け入れない（リダイレクトは失敗として扱う）。
 * - 1回の取得の時間と、受け入れる大きさ（1MiB）に上限がある。
 * - 取得や検査に失敗しても、最後に受け入れた一覧を使い続ける。一覧は全体を受け入れるか全体を捨てる。
 * - 取得は同時に1つだけで、前回の試行から一定時間は繰り返さない（配信画面の数にかかわらず取得先への負荷を抑える）。
 */
import {
	MENU_CATALOG_MAX_BODY_BYTES,
	type MenuCatalog,
	parseMenuCatalog,
	parsePlainHttpsUrl,
} from '../lib/menu-catalog'

/** 1回の取得（接続から本文を読み終えるまで）の上限。 */
export const MENU_CATALOG_FETCH_TIMEOUT_MS = 5_000
/** 前回の取得の試行から、次の取得を始めるまでの最短の間隔。 */
export const MENU_CATALOG_MIN_FETCH_INTERVAL_MS = 10_000

type FetchFailureKind =
	| 'invalid-url'
	| 'timeout'
	| 'network'
	| 'status'
	| 'too-large'
	| 'read'
	| 'invalid-body'

/** 取得の失敗。URL や応答の内容を含めず、分類だけを持つ。 */
class FetchFailure extends Error {
	readonly kind: FetchFailureKind
	constructor(kind: FetchFailureKind) {
		super(`menu catalog fetch failed: ${kind}`)
		this.kind = kind
	}
}

export type MenuCatalogSnapshot =
	| { configured: false }
	| { configured: true; catalog: MenuCatalog | undefined }

type MenuCatalogSourceOptions = {
	/** 取得先。設定がなければ undefined か空。呼ぶたびに読む（テストと運用での差し替えのため）。 */
	getUrl: () => string | undefined
	fetchImpl?: typeof fetch
	now?: () => number
	timeoutMs?: number
	minIntervalMs?: number
	log?: (message: string) => void
}

const isTimeout = (error: unknown): boolean =>
	error instanceof Error &&
	(error.name === 'TimeoutError' || error.name === 'AbortError')

const readBody = async (
	response: Response,
	signal: AbortSignal,
): Promise<Uint8Array> => {
	const declared = Number(response.headers.get('content-length'))
	if (Number.isFinite(declared) && declared > MENU_CATALOG_MAX_BODY_BYTES) {
		await response.body?.cancel().catch(() => undefined)
		throw new FetchFailure('too-large')
	}
	if (!response.body) {
		return new Uint8Array(0)
	}
	const reader = response.body.getReader()
	const chunks: Uint8Array[] = []
	let total = 0
	try {
		for (;;) {
			const { done, value } = await reader.read()
			if (done) {
				break
			}
			total += value.byteLength
			if (total > MENU_CATALOG_MAX_BODY_BYTES) {
				await reader.cancel().catch(() => undefined)
				throw new FetchFailure('too-large')
			}
			chunks.push(value)
		}
	} catch (error) {
		if (error instanceof FetchFailure) {
			throw error
		}
		throw new FetchFailure(
			signal.aborted || isTimeout(error) ? 'timeout' : 'read',
		)
	}
	const body = new Uint8Array(total)
	let offset = 0
	for (const chunk of chunks) {
		body.set(chunk, offset)
		offset += chunk.byteLength
	}
	return body
}

export const createMenuCatalogSource = (options: MenuCatalogSourceOptions) => {
	const fetchImpl = options.fetchImpl ?? fetch
	const now = options.now ?? Date.now
	const timeoutMs = options.timeoutMs ?? MENU_CATALOG_FETCH_TIMEOUT_MS
	const minIntervalMs =
		options.minIntervalMs ?? MENU_CATALOG_MIN_FETCH_INTERVAL_MS
	// 取得先の情報を含めない分類だけをログに出す。
	const log = options.log ?? ((message) => console.warn(message))

	let current: MenuCatalog | undefined
	let lastAttemptAt: number | undefined
	let consecutiveFailures = 0
	let inFlight: Promise<void> | undefined

	const fetchCatalog = async (rawUrl: string): Promise<void> => {
		const url = parsePlainHttpsUrl(rawUrl)
		if (!url) {
			throw new FetchFailure('invalid-url')
		}

		const controller = new AbortController()
		const timer = setTimeout(() => controller.abort(), timeoutMs)
		try {
			let response: Response
			try {
				response = await fetchImpl(url.href, {
					method: 'GET',
					headers: { accept: 'application/json' },
					// 別の場所へ飛ばされた先の内容は受け入れない。
					redirect: 'manual',
					signal: controller.signal,
				})
			} catch (error) {
				// 例外のメッセージには取得先のホスト名などが入るため、分類だけを残す。
				throw new FetchFailure(
					controller.signal.aborted || isTimeout(error) ? 'timeout' : 'network',
				)
			}
			if (response.status !== 200) {
				await response.body?.cancel().catch(() => undefined)
				throw new FetchFailure('status')
			}
			const body = await readBody(response, controller.signal)
			const parsed = parseMenuCatalog(body)
			if (!parsed.ok) {
				throw new FetchFailure('invalid-body')
			}
			current = parsed.catalog
		} finally {
			clearTimeout(timer)
		}
	}

	const refresh = async (rawUrl: string): Promise<void> => {
		lastAttemptAt = now()
		try {
			await fetchCatalog(rawUrl)
			if (consecutiveFailures > 0) {
				log('[menu-catalog] 取得できるようになりました')
			}
			consecutiveFailures = 0
		} catch (error) {
			consecutiveFailures++
			const kind = error instanceof FetchFailure ? error.kind : 'network'
			// 失敗が続く間にログがあふれないよう、最初の1回と10回ごとに出す。
			if (consecutiveFailures === 1 || consecutiveFailures % 10 === 0) {
				log(
					`[menu-catalog] 取得に失敗しました（原因: ${kind}、連続${consecutiveFailures}回）。最後に読めた一覧で続けます`,
				)
			}
		}
	}

	return {
		/**
		 * 最後に受け入れた一覧を返す。前回の試行から間隔が空いていれば、先に取得し直す。
		 * 失敗は例外にせず、それまでの一覧を返す。
		 */
		async get(): Promise<MenuCatalogSnapshot> {
			const rawUrl = options.getUrl()?.trim()
			if (!rawUrl) {
				return { configured: false }
			}
			if (!inFlight) {
				const due =
					lastAttemptAt === undefined ||
					now() - lastAttemptAt >= minIntervalMs ||
					now() < lastAttemptAt
				if (due) {
					inFlight = refresh(rawUrl).finally(() => {
						inFlight = undefined
					})
				}
			}
			await inFlight
			return { configured: true, catalog: current }
		},
	}
}

let shared: ReturnType<typeof createMenuCatalogSource> | undefined

/** API ルートが使う、プロセスで1つの取得元。取得先は環境変数 `MENU_CATALOG_URL` だけで決まる。 */
export const getMenuCatalogSource = () => {
	shared ??= createMenuCatalogSource({
		getUrl: () => process.env.MENU_CATALOG_URL,
	})
	return shared
}
