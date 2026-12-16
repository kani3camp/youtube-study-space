import { type FC, useCallback } from 'react'
import { useMeasuredText } from '../hooks/use-measured-text'
import { fitSingleLineSize, type MeasureEm } from '../lib/seat-text-fit'
import * as styles from '../styles/BgmLabel.styles'
import { MusicIcon } from './MonitorIcons'

type BgmLabelProps = {
	title: string
	artist: string
}

/** 再生中の曲名とアーティスト名。どちらも1行で、曲名は入る大きさまで縮め、それでも入らない分は「…」で省略する。 */
const BgmLabel: FC<BgmLabelProps> = ({ title, artist }) => {
	const computeTitleSize = useCallback(
		(measureEm: MeasureEm) =>
			fitSingleLineSize(
				title,
				styles.TITLE_WIDTH_PX,
				styles.TITLE_MAX_SIZE_PX,
				styles.TITLE_MIN_SIZE_PX,
				measureEm,
			),
		[title],
	)
	const titleSizePx = useMeasuredText(
		styles.TITLE_FONT_WEIGHT,
		computeTitleSize,
	)
	return (
		<div css={styles.bgmLabel}>
			<MusicIcon />
			<div css={styles.texts}>
				<div css={styles.title} style={{ fontSize: titleSizePx }}>
					{title}
				</div>
				<div css={styles.artist}>{artist}</div>
			</div>
		</div>
	)
}

export default BgmLabel
