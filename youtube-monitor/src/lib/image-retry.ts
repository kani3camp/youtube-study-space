/** 最初の失敗から画像を読み込み直すまでの時間。失敗のたびに2倍に延ばす。 */
export const IMAGE_RETRY_DELAY_MS = 5_000
/**
 * 画面と同じサーバーが配る画像（部屋・メニュー・背景）の、間隔の上限。
 * サーバーが長く止まった後も、動き始めればすぐ元へ戻るよう短くする。
 */
export const MAX_LOCAL_IMAGE_RETRY_DELAY_MS = 30_000
/** 外部の画像（利用者のアイコン）の、間隔の上限。消えた画像を何度も取りに行かないよう長くする。 */
export const MAX_EXTERNAL_IMAGE_RETRY_DELAY_MS = 5 * 60_000

/** 続けて numFailures 回失敗した画像 src を、次に読み込み直すまでの時間 */
export const getImageRetryDelayMs = (
	src: string | undefined,
	numFailures: number,
): number =>
	Math.min(
		IMAGE_RETRY_DELAY_MS * 2 ** (numFailures - 1),
		src?.startsWith('/')
			? MAX_LOCAL_IMAGE_RETRY_DELAY_MS
			: MAX_EXTERNAL_IMAGE_RETRY_DELAY_MS,
	)
