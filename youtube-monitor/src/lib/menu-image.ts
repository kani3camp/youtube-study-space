/**
 * 一覧（menu.json）の画像は `https` の `.svg` の URL で、そのままブラウザが表示する（変換しない）。
 * next/image は、パスの末尾が `.svg` の画像だけを変換なしで出すため、`a%2Esvg` や `a.svg#top` のように
 * 検査は通るが末尾が `.svg` でない URL は、設定にないホストとして描けなくなる。
 * 絶対 URL の画像は常に変換しないことで、検査が受け入れる形と描ける形をそろえる。
 * 相対パス（public/ の画像）の扱いは変えない。
 */
export const isRemoteMenuImage = (src: string): boolean =>
	/^https:\/\//i.test(src)
