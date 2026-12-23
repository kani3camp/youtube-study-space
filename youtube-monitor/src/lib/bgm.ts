/**
 * ランダムにBGMを選ぶ。
 * @returns {Bgm} 選択したBGM
 */
export async function getCurrentRandomBgm(
	signal?: AbortSignal,
): Promise<string> {
	const res = await fetch('/api/bgm', { signal })
	const file = (await res.json()).file
	console.log(file)

	if (file) {
		return file
	}
	throw Error('no bgm file.')
}
