// ページ移動の後、読み上げとキーボード操作が本文の先頭から始まるようにフォーカスを移す。
// ログインのように「確認中」の表示が確認後に本体へ差し替わる画面では、フォーカスした要素が
// 取り除かれて body へ落ちる。利用者が操作を始めるまでは、差し替わった本文の先頭へ移し直す。
const settleLimit = 10_000

function routeStart(doc: Document) {
	const target =
		doc.querySelector<HTMLElement>('main h1') ??
		doc.querySelector<HTMLElement>('main')
	if (!target) return null
	target.tabIndex = -1
	target.focus({ preventScroll: true })
	return target
}

export function focusRouteStart(doc: Document = document): () => void {
	let target = routeStart(doc)
	if (!target) return () => {}
	const stop = () => {
		observer.disconnect()
		clearTimeout(timer)
		doc.removeEventListener('keydown', stop, true)
		doc.removeEventListener('pointerdown', stop, true)
	}
	const observer = new MutationObserver(() => {
		if (target?.isConnected) return
		// 利用者が別の場所へフォーカスしていれば奪わない。
		if (doc.activeElement && doc.activeElement !== doc.body) return stop()
		target = routeStart(doc) ?? target
	})
	observer.observe(doc.body, { childList: true, subtree: true })
	const timer = setTimeout(stop, settleLimit)
	doc.addEventListener('keydown', stop, true)
	doc.addEventListener('pointerdown', stop, true)
	return stop
}
