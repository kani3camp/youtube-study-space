// どれか1つでも中断されたら、同じ理由で中断される信号を作る。AbortSignal.anyと同じ動きを、
// それがないブラウザ（iOS 17.4・Chrome 116・Firefox 124より前）でも使えるようにする。
// releaseは元の信号に付けた聞き手を外す。外した後は中断が伝わらないので、使い終わってから呼ぶ。
export function linkSignals(signals: AbortSignal[]): {
	signal: AbortSignal
	release: () => void
} {
	if (typeof AbortSignal.any === 'function')
		return { signal: AbortSignal.any(signals), release: () => {} }
	const controller = new AbortController()
	const release = () => {
		for (const signal of signals) signal.removeEventListener('abort', abort)
	}
	const abort = () => {
		const source = signals.find((signal) => signal.aborted)
		release()
		controller.abort(source?.reason)
	}
	if (signals.some((signal) => signal.aborted)) abort()
	else for (const signal of signals) signal.addEventListener('abort', abort)
	return { signal: controller.signal, release }
}
