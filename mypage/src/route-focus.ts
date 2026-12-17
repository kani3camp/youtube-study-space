// ページ移動の後、読み上げとキーボード操作が本文の先頭から始まるようにフォーカスを移す。
//
// ログインのように「確認中」の表示が確認後に本体へ差し替わる画面では、本文は次の順に変わる。
//   見出しだけの確認中 → 見出しのない確認中（main） → 見出しのある本体（同じ main を使い回す）
// 置いた要素が取り除かれて body へ落ちても、main に仮置きしたまま見出しが現れても、
// 利用者が操作を始めるまでは「いま最も良い開始位置（main の h1、なければ main）」へ置き直す。
const settleLimit = 10_000

export function focusRouteStart(doc: Document = document): () => void {
	const start = () =>
		doc.querySelector<HTMLElement>('main h1') ??
		doc.querySelector<HTMLElement>('main')
	let placed: HTMLElement | null = null
	let placing = false
	const place = (target: HTMLElement) => {
		placed = target
		placing = true
		try {
			target.tabIndex = -1
			target.focus({ preventScroll: true })
		} finally {
			placing = false
		}
	}
	const first = start()
	if (!first) return () => {}
	place(first)
	const stop = () => {
		observer.disconnect()
		clearTimeout(timer)
		doc.removeEventListener('keydown', stop, true)
		doc.removeEventListener('pointerdown', stop, true)
		doc.removeEventListener('focusin', moved, true)
	}
	// 読み上げや音声操作はキーもタップも出さないため、フォーカスの移動でも止める。
	const moved = (event: FocusEvent) => {
		if (!placing && event.target !== placed) stop()
	}
	const observer = new MutationObserver(() => {
		const next = start()
		if (!next || next === placed) return
		const held = doc.activeElement
		if (held && held !== doc.body && held !== placed) return stop()
		place(next)
	})
	observer.observe(doc.body, { childList: true, subtree: true })
	const timer = setTimeout(stop, settleLimit)
	doc.addEventListener('keydown', stop, true)
	doc.addEventListener('pointerdown', stop, true)
	doc.addEventListener('focusin', moved, true)
	return stop
}
