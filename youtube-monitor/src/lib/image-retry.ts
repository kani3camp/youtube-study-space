/** 最初の失敗から画像を読み込み直すまでの時間。失敗のたびに2倍に延ばす。 */
export const IMAGE_RETRY_DELAY_MS = 5_000
const MAX_IMAGE_RETRY_DELAY_MS = 5 * 60_000

/** 続けて numFailures 回失敗した画像を、次に読み込み直すまでの時間 */
export const getImageRetryDelayMs = (numFailures: number): number =>
	Math.min(
		IMAGE_RETRY_DELAY_MS * 2 ** (numFailures - 1),
		MAX_IMAGE_RETRY_DELAY_MS,
	)
