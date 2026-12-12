import { useTranslation } from 'next-i18next/pages'
import type { FC } from 'react'
import { cumulativeWorkColors } from '../lib/cumulative-work-colors'
import * as styles from '../styles/ColorBar.styles'
import { componentBackground, componentStyle } from '../styles/common.style'

/** 目盛りの値と、15分割中の位置（0〜14）。leftPercent = position * 100 / 15 */
const SCALE_VALUES = [0, 20, 70, 200, 500, 1000] as const
const SCALE_POSITIONS = [0, 3, 6, 9, 12, 14] as const
const SEGMENTS = 15

const SCALE_LABELS = SCALE_VALUES.map((value, i) => ({
	value,
	leftPercent: (100 * SCALE_POSITIONS[i]) / SEGMENTS,
}))

const ColorBar: FC = () => {
	const { t } = useTranslation()

	return (
		<div css={[styles.shape, componentBackground]}>
			<div css={[styles.colorBar, componentStyle]}>
				<div css={styles.title}>{t('colorBar.title')}</div>
				<div css={styles.scaleWrapper}>
					<div css={styles.labels}>
						{SCALE_LABELS.map(({ value, leftPercent }) => (
							<div
								key={value}
								css={[styles.label, styles.labelPosition(leftPercent)]}
							>
								{value}h
							</div>
						))}
					</div>
					<div css={styles.colorBarStrip}>
						{cumulativeWorkColors.map(({ hex }) => (
							<div
								key={hex}
								css={styles.colorBox}
								style={{ backgroundColor: hex }}
							/>
						))}
					</div>
				</div>
			</div>
		</div>
	)
}

export default ColorBar
