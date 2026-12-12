import { useTranslation } from 'next-i18next/pages'
import type { FC } from 'react'
import { cumulativeWorkColors } from '../lib/cumulative-work-colors'
import * as styles from '../styles/ColorBar.styles'
import * as sidebarStyles from '../styles/Sidebar.styles'

const LABELED_HOURS: readonly number[] = [0, 20, 70, 200, 500, 1000]

/** 目盛りは、その時間から始まる色の左端に置く。 */
export const colorBarLabels = cumulativeWorkColors.flatMap(
	({ fromHours }, index) =>
		LABELED_HOURS.includes(fromHours)
			? [
					{
						hours: fromHours,
						leftPercent: (100 * index) / cumulativeWorkColors.length,
					},
				]
			: [],
)

const ColorBar: FC = () => {
	const { t } = useTranslation()

	return (
		<div css={styles.colorBar}>
			<div css={sidebarStyles.heading}>
				<div css={[sidebarStyles.title, styles.title]}>
					{t('colorBar.title')}
				</div>
				<div css={[sidebarStyles.note, styles.unit]}>{t('colorBar.unit')}</div>
			</div>
			<div css={styles.strip}>
				{cumulativeWorkColors.map(({ hex }) => (
					<div
						key={hex}
						css={styles.segment}
						style={{ backgroundColor: hex }}
					/>
				))}
			</div>
			<div css={styles.labels}>
				{colorBarLabels.map(({ hours, leftPercent }) => (
					<span
						key={hours}
						css={styles.label}
						style={{ left: `${leftPercent}%` }}
					>
						{hours}
					</span>
				))}
			</div>
		</div>
	)
}

export default ColorBar
