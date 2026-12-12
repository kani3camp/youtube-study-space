/** @jsxImportSource @emotion/react */
import { useTranslation } from 'next-i18next/pages'
import { type FC, memo, useEffect, useState } from 'react'
import { useInterval } from '../lib/common'
import { formatMonitorDate, formatMonitorTime } from '../lib/monitor-date'
import * as styles from '../styles/Clock.styles'

const Clock: FC = () => {
	const { i18n } = useTranslation()
	const [now, setNow] = useState<Date | null>(null)

	useEffect(() => {
		setNow(new Date())
	}, [])

	useInterval(() => {
		setNow((prev) => (prev ? new Date() : null))
	}, 1000)

	return (
		<div css={styles.clock}>
			<div css={styles.date}>
				{now ? formatMonitorDate(now, i18n.language) : '--'}
			</div>
			<div css={styles.time}>{now ? formatMonitorTime(now) : '--:--'}</div>
		</div>
	)
}

export default memo(Clock)
