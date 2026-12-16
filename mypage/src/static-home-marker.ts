// ビルドが「/」のHTMLにだけ置く静的トップ（#root の外）の id。
// アプリの最初の描画と同じコミットで取り除き、置き換えの間に空白や二重表示を見せない。
export const staticHomeID = 'static-home'

const focusable = 'a[href], button:not(:disabled)'
const identity = (element: Element) =>
	`${element.localName}|${element.getAttribute('href')}|${element.textContent}`

// 静的トップを取り除く。キーボード操作中でフォーカスが静的トップの中にあるときだけ、
// アプリ側の同じリンク・ボタンへフォーカスを移してから取り除く（なければ何もしない）。
export function removeStaticHome(staticHome: Element, app: Element) {
	const focused = document.activeElement
	if (focused && focused !== staticHome && staticHome.contains(focused)) {
		const key = identity(focused)
		for (const candidate of app.querySelectorAll<HTMLElement>(focusable))
			if (identity(candidate) === key) {
				candidate.focus()
				break
			}
	}
	staticHome.remove()
}
