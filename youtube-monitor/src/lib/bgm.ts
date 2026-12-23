const BGM_DIRECTORY = '/audio/'

/**
 * ランダムに BGM を選び、同じサイトの /audio/ 以下のパスを返す。
 * それ以外の値は再生にも取得にも使わない。
 */
export async function getCurrentRandomBgm(
	signal?: AbortSignal,
): Promise<string> {
	const res = await fetch('/api/bgm', { signal })
	const file: unknown = (await res.json()).file
	console.log(file)

	if (typeof file !== 'string' || !isInBgmDirectory(file)) {
		throw Error('no bgm file.')
	}
	// 先頭を固定の文字列で組み立て、応答の値で別のサイトの URL にならないようにする。
	return `/audio/${file.slice(BGM_DIRECTORY.length)}`
}

/** ブラウザーが `..` などを解決した後の場所で確かめる。 */
const isInBgmDirectory = (file: string): boolean => {
	const { origin } = window.location
	const url = new URL(file, origin)
	return (
		file.startsWith(BGM_DIRECTORY) &&
		url.origin === origin &&
		url.pathname.startsWith(BGM_DIRECTORY)
	)
}
