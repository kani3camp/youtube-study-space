import type { FC } from 'react'
import * as styles from '../styles/BgmLabel.styles'
import { MusicIcon } from './MonitorIcons'

type BgmLabelProps = {
	title: string
	artist: string
}

/** 再生中の曲名とアーティスト名。曲名は2行まで、アーティスト名は1行で、入らない分は「…」で省略する。 */
const BgmLabel: FC<BgmLabelProps> = ({ title, artist }) => (
	<div css={styles.bgmLabel}>
		<MusicIcon />
		<div css={styles.texts}>
			<div css={styles.title}>{title}</div>
			<div css={styles.artist}>{artist}</div>
		</div>
	</div>
)

export default BgmLabel
