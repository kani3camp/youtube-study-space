/** @jsxImportSource @emotion/react */
import { useTranslation } from 'next-i18next/pages'
import { memo, useCallback, useEffect, useMemo, useState } from 'react'
import { useInterval } from '../lib/common'
import {
	computeRemaining,
	FALLBACK_REMAINING,
	formatRemainingTime,
} from '../lib/timer'
import { monitorColor } from '../styles/MonitorPalette.styles'
import * as styles from '../styles/Timer.styles'
import { LeafIcon, PencilIcon } from './MonitorIcons'
import SkyBackdrop from './SkyBackdrop'

const UPDATE_INTERVAL_MS = 100

/** 真上から左回りに1周する輪。残り時間の分だけ塗る。 */
const RING_PATH = 'M 150,32 a 118,118 0 0 0 0,236 a 118,118 0 0 0 0,-236'

const Timer = memo(function Timer() {
	const { t } = useTranslation()
	const [now, setNow] = useState<Date | null>(null)

	useEffect(() => {
		setNow(new Date())
	}, [])

	useInterval(
		useCallback(() => {
			setNow((prev) => (prev ? new Date() : null))
		}, []),
		UPDATE_INTERVAL_MS,
	)

	const { remainingSec, percentage, isStudy, nextLabel, nextDurationMin } =
		useMemo(() => (now ? computeRemaining(now) : FALLBACK_REMAINING), [now])

	const { minutes, seconds } = formatRemainingTime(remainingSec)
	const isReady = now !== null
	const stateColor = monitorColor(isStudy ? 'work' : 'break')

	return (
		<div css={styles.timer}>
			<SkyBackdrop />
			<svg
				viewBox="0 0 300 300"
				width="340"
				height="340"
				aria-hidden="true"
				css={styles.ring}
			>
				<path d={RING_PATH} stroke={monitorColor('track')} />
				{isReady && percentage > 0 && (
					<path
						data-testid="timer-progress"
						d={RING_PATH}
						stroke={stateColor}
						pathLength={100}
						strokeDasharray={`${percentage} 200`}
					/>
				)}
			</svg>
			<div css={styles.labels}>
				<div css={styles.state} style={{ color: stateColor }}>
					{isReady && (
						<>
							{isStudy ? <PencilIcon /> : <LeafIcon />}
							{t(isStudy ? 'study' : 'break')}
						</>
					)}
				</div>
				<div css={styles.remaining}>
					{isReady ? `${minutes}:${seconds}` : '--:--'}
				</div>
				<div css={styles.next}>
					{isReady &&
						t('timer.next', { state: t(nextLabel), minutes: nextDurationMin })}
				</div>
			</div>
		</div>
	)
})

export default Timer
