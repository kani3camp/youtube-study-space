import { useRouter } from 'next/compat/router'
import { createContext, useContext, useEffect, useState } from 'react'
import { isDebugEnabled } from '../lib/constants'
import { resolveMinuteOfDay } from '../lib/time-theme'

/** 見本とテストで時刻を決める値（0時からの分数）。指定しなければ今の時刻を使う。 */
export const FixedMinuteOfDayContext = createContext<number | undefined>(
	undefined,
)

/** 枠や席札の配色（use-time-theme.ts）と同じ間隔 */
const UPDATE_INTERVAL_MS = 30_000

/**
 * 部屋の絵の時刻（日本時間の0時からの分数）。最初に時刻を調べるまでは undefined。
 * 時計は3Dで描いた部屋の中だけで動かし、ほかの部屋と画面を描き直させない。
 */
export const useMinuteOfDay = (): number | undefined => {
	const fixed = useContext(FixedMinuteOfDayContext)
	const { timeTheme, textTone } = useRouter()?.query ?? {}
	const [minuteOfDay, setMinuteOfDay] = useState<number>()

	useEffect(() => {
		if (fixed !== undefined) {
			return
		}
		const update = () =>
			setMinuteOfDay(
				resolveMinuteOfDay(new Date(), timeTheme, textTone, isDebugEnabled()),
			)
		update()
		const intervalId = window.setInterval(update, UPDATE_INTERVAL_MS)
		return () => window.clearInterval(intervalId)
	}, [fixed, timeTheme, textTone])

	return fixed ?? minuteOfDay
}
