import { useTranslation } from 'next-i18next/pages'
import { type FC, memo, useCallback, useMemo, useRef } from 'react'
import { useElementWidth } from '../hooks/use-element-width'
import { useMeasuredText } from '../hooks/use-measured-text'
import { useRotatingItem } from '../hooks/use-rotating-item'
import type { MeasureEm } from '../lib/seat-text-fit'
import { countFittingChips } from '../lib/trend-fit'
import { MAX_TREND_GENRES, sanitizeTrendGenres } from '../lib/work-name-trend'
import * as styles from '../styles/TrendBoard.styles'
import type { WorkNameTrend } from '../types/api'
import { TrendIcon } from './MonitorIcons'

export const TREND_HOLD_MS = 10_000
export const TREND_FADE_MS = 600
export { MAX_TREND_GENRES }

type TrendGenre = WorkNameTrend['ranking'][number]

const isSameGenre = (a: TrendGenre, b: TrendGenre): boolean =>
	a.genre === b.genre &&
	a.count === b.count &&
	a.examples.length === b.examples.length &&
	a.examples.every((example, index) => example === b.examples[index])

const GenreContent: FC<{ genre: TrendGenre; rowWidthPx: number }> = ({
	genre: { genre, count, examples },
	rowWidthPx,
}) => {
	const { t } = useTranslation()
	const countLabel = t('work_name_trend.count', { value: count })
	const computeChipCount = useCallback(
		(measureEm: MeasureEm) =>
			countFittingChips(examples, rowWidthPx, measureEm),
		[examples, rowWidthPx],
	)
	const chipCount = useMeasuredText(styles.TREND_TEXT_WEIGHT, computeChipCount)
	return (
		<>
			<div css={styles.headline}>
				<div css={styles.genre}>{genre}</div>
				<div css={styles.count}>{countLabel}</div>
			</div>
			{chipCount > 0 && (
				<div css={styles.chips} data-testid="trend-chips">
					{examples.slice(0, chipCount).map((example, index) => (
						<div
							// biome-ignore lint/suspicious/noArrayIndexKey: 同じ作業例が重なることがある
							key={index}
							css={styles.chip}
							data-testid="trend-chip"
						>
							{example}
						</div>
					))}
				</div>
			)}
		</>
	)
}

type TrendBoardProps = {
	workNameTrend: WorkNameTrend
}

/** 作業トレンド。1ジャンルずつ順に表示する。 */
const TrendBoard: FC<TrendBoardProps> = ({ workNameTrend }) => {
	const { t } = useTranslation()
	const genres = useMemo(
		() => sanitizeTrendGenres(workNameTrend),
		[workNameTrend],
	)
	const { item, isVisible } = useRotatingItem(genres, isSameGenre, {
		holdMs: TREND_HOLD_MS,
		fadeMs: TREND_FADE_MS,
	})
	const contentRef = useRef<HTMLDivElement>(null)
	const rowWidthPx = useElementWidth(contentRef)

	return (
		<div css={styles.trendBoard}>
			<div css={styles.label}>
				<TrendIcon />
				{t('work_name_trend.title')}
			</div>
			<div
				ref={contentRef}
				css={styles.content}
				data-testid="trend-content"
				style={{
					opacity: isVisible ? 1 : 0,
					transition: `opacity ${TREND_FADE_MS}ms ease`,
				}}
			>
				{item ? (
					<GenreContent genre={item} rowWidthPx={rowWidthPx} />
				) : (
					<div css={styles.headline}>
						<div css={styles.count}>{t('work_name_trend.updating')}</div>
					</div>
				)}
			</div>
		</div>
	)
}

export default memo(TrendBoard)
