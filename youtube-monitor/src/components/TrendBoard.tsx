import { useTranslation } from 'next-i18next/pages'
import { type FC, memo, useCallback, useMemo } from 'react'
import { useMeasuredText } from '../hooks/use-measured-text'
import { useRotatingItem } from '../hooks/use-rotating-item'
import type { MeasureEm } from '../lib/seat-text-fit'
import { countFittingExamples, TREND_EXAMPLE_SEPARATOR } from '../lib/trend-fit'
import { MAX_TREND_GENRES, sanitizeTrendGenres } from '../lib/work-name-trend'
import * as styles from '../styles/TrendBoard.styles'
import type { WorkNameTrend } from '../types/api'
import { BookIcon } from './MonitorIcons'

export const TREND_HOLD_MS = 10_000
export const TREND_FADE_MS = 600
export { MAX_TREND_GENRES }

type TrendGenre = WorkNameTrend['ranking'][number]

const isSameGenre = (a: TrendGenre, b: TrendGenre): boolean =>
	a.genre === b.genre &&
	a.count === b.count &&
	a.examples.length === b.examples.length &&
	a.examples.every((example, index) => example === b.examples[index])

const GenreContent: FC<{ genre: TrendGenre; label: string }> = ({
	genre: { genre, count, examples },
	label,
}) => {
	const { t } = useTranslation()
	const countLabel = t('work_name_trend.count', { value: count })
	const computeExampleCount = useCallback(
		(measureEm: MeasureEm) =>
			countFittingExamples({ label, examples }, measureEm),
		[label, examples],
	)
	const exampleCount = useMeasuredText(
		styles.TREND_TEXT_WEIGHT,
		computeExampleCount,
	)
	return (
		<>
			<div css={styles.headline}>
				<div css={styles.genre}>{genre}</div>
				<div css={styles.count}>{countLabel}</div>
			</div>
			{exampleCount > 0 && (
				<div css={styles.examples} data-testid="trend-examples">
					{examples.slice(0, exampleCount).join(TREND_EXAMPLE_SEPARATOR)}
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
	const label = t('work_name_trend.title')

	return (
		<div css={styles.trendBoard}>
			<div css={styles.label}>
				<BookIcon />
				{label}
			</div>
			<div
				css={styles.content}
				data-testid="trend-content"
				style={{
					opacity: isVisible ? 1 : 0,
					transition: `opacity ${TREND_FADE_MS}ms ease`,
				}}
			>
				{item ? (
					<GenreContent genre={item} label={label} />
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
