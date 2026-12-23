import type { SetDesiredMaxSeatsResponse } from '../types/api'
import api from './api-config'
import fetcher from './fetcher'

export type DesiredMaxSeats = {
	general: number
	member: number
}

/**
 * 希望席数を決めた値が、サーバーとそろっている間の印。購読が未同期を知らせると、
 * React の描画を待たずに isCurrent が false になる。
 */
export type SeatControlSync = {
	isCurrent: boolean
}

/** 応答がないまま次の送信を止め続けないための上限。API Gateway の上限（29秒）より長くする。 */
export const MAX_SEATS_REQUEST_TIMEOUT_MS = 30_000
/** 送信に失敗してから送り直すまでの時間。失敗のたびに2倍に延ばす。 */
export const MAX_SEATS_RETRY_BASE_DELAY_MS = 5_000
export const MAX_SEATS_RETRY_MAX_DELAY_MS = 60_000

type SendResult = 'succeeded' | 'failed' | 'rejected'

const isSame = (a: DesiredMaxSeats, b: DesiredMaxSeats): boolean =>
	a.general === b.general && a.member === b.member

/** 内容を理由に断られた要求。同じ値を送り直しても通らない。 */
const isRejection = (error: unknown): boolean =>
	error instanceof Response &&
	error.status >= 400 &&
	error.status < 500 &&
	error.status !== 408 &&
	error.status !== 429

const send = async ({
	general,
	member,
}: DesiredMaxSeats): Promise<SendResult> => {
	const controller = new AbortController()
	const timeoutId = window.setTimeout(
		() => controller.abort(),
		MAX_SEATS_REQUEST_TIMEOUT_MS,
	)
	// fetcher は設定不足のとき Promise を返す前に例外を投げるため、try で囲む。
	// 席数変更の失敗は Firestore の読み取りエラーとして扱わず、購読と表示を続ける。
	try {
		await fetcher<SetDesiredMaxSeatsResponse>(api.setDesiredMaxSeats, {
			method: 'POST',
			body: JSON.stringify({
				desired_max_seats: general,
				desired_member_max_seats: member,
			}),
			signal: controller.signal,
		})
		console.log('request succeeded')
		return 'succeeded'
	} catch (error) {
		console.error('request failed', error)
		return isRejection(error) ? 'rejected' : 'failed'
	} finally {
		window.clearTimeout(timeoutId)
	}
}

/**
 * 希望席数を1件ずつ送る。送信中に値が変わったら、終わってから最新の値だけを送る。
 * 並べて送ると、古い値が後から書き込まれて残ることがある。順序を守るのはこの送信器の中だけで、
 * 打ち切った要求が後から処理された場合、画面を開き直した場合、別の画面からの送信がある場合の
 * 書き込みの順序は保証しない。
 * 送る直前に sync を確かめ、値を決めた後に未同期になっていれば送らない。
 * 失敗したら間隔を空けて最新の値を送り直し、その間は席が変わっても送らない。
 */
export const createDesiredMaxSeatsSender = () => {
	let wanted: DesiredMaxSeats | undefined
	let wantedSync: SeatControlSync | undefined
	let isSending = false
	let numFailures = 0
	let retryTimeoutId: number | undefined

	const sendWanted = async (): Promise<void> => {
		if (!wanted || !wantedSync?.isCurrent) {
			return
		}
		const sending = wanted
		const sendingSync = wantedSync
		isSending = true
		const result = await send(sending)
		isSending = false
		if (result === 'failed') {
			retryTimeoutId = window.setTimeout(
				() => {
					retryTimeoutId = undefined
					void sendWanted()
				},
				Math.min(
					MAX_SEATS_RETRY_BASE_DELAY_MS * 2 ** numFailures,
					MAX_SEATS_RETRY_MAX_DELAY_MS,
				),
			)
			numFailures += 1
			return
		}
		numFailures = 0
		if (!wanted) {
			return
		}
		// 断られた後に同期し直していれば、設定が変わって通ることがあるため、同じ値でも1回送る。
		const isAskedAnew = result === 'rejected' && wantedSync !== sendingSync
		if (isAskedAnew || !isSame(wanted, sending)) {
			void sendWanted()
		}
	}

	return {
		/**
		 * 希望席数を伝える。今の席数と同じで送る必要がなければ undefined を渡し、送り直しもやめる。
		 * 失敗した後の待ち時間は残り、次に値を渡しても、待ち終わってから送る。
		 */
		request: (
			desired: DesiredMaxSeats | undefined,
			sync?: SeatControlSync,
		): void => {
			wanted = desired
			wantedSync = sync
			if (wanted && !isSending && retryTimeoutId === undefined) {
				void sendWanted()
			}
		},
	}
}
