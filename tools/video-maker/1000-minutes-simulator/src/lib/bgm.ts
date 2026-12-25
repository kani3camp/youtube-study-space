const BGM_DIRECTORY = '/audio/'

/**
 * ランダムに BGM を選び、同じサイトの /audio/ 以下の URL のパスを返す。
 * それ以外の値は再生にも取得にも使わない。
 */
export async function getCurrentRandomBgm(): Promise<string> {
	const res = await fetch('/api/bgm')
	const file: unknown = (await res.json()).file
	console.log(file)

	if (typeof file !== 'string' || !file.startsWith(BGM_DIRECTORY)) {
		throw Error('no bgm file.')
	}
	// `#` や `?` を含むファイル名も、URL の区切りと取り違えないように名前ごとに変換する。
	const encodedNames = file
		.slice(BGM_DIRECTORY.length)
		.split('/')
		.map((name) => encodeURIComponent(name))
	const path = `/audio/${encodedNames.join('/')}`
	// ブラウザーが `..` を解決した後の場所で確かめる。
	if (
		!new URL(path, window.location.origin).pathname.startsWith(BGM_DIRECTORY)
	) {
		throw Error('no bgm file.')
	}
	return path
}

export type Bgm = {
	title: string
	artist: string
	file: string
	forPart: string[]
}

export const AllPartType = ['AllPartType']
