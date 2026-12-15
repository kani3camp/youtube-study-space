import { useEffect, useState } from 'react'
import { monitorFadeSeconds } from '../lib/monitor-palette'

/**
 * 文字の明暗が反転した後、面の色が新しい時間帯の色に落ち着くまで true を返す。
 * 反転した直後の面は中間の明るさなので、その間は時間帯の色付き文字では読みにくい。
 */
export const useBridgeExit = (contrastBridge: boolean): boolean => {
	const [previousBridge, setPreviousBridge] = useState(contrastBridge)
	const [isExiting, setIsExiting] = useState(false)

	// 描画の途中で合わせ、色付き文字が中間の面に載る瞬間を作らない。
	if (previousBridge !== contrastBridge) {
		setPreviousBridge(contrastBridge)
		setIsExiting(previousBridge)
	}

	useEffect(() => {
		if (!isExiting) {
			return
		}
		const timeoutId = window.setTimeout(
			() => setIsExiting(false),
			monitorFadeSeconds * 1000,
		)
		return () => window.clearTimeout(timeoutId)
	}, [isExiting])

	return isExiting
}
