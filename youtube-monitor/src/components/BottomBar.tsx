import { type ComponentProps, type FC, memo } from 'react'
import * as styles from '../styles/BottomBar.styles'
import RoomStatus from './RoomStatus'
import TrendBoard from './TrendBoard'

type BottomBarProps = ComponentProps<typeof RoomStatus> &
	ComponentProps<typeof TrendBoard>

const BottomBar: FC<BottomBarProps> = ({ workNameTrend, ...roomStatus }) => (
	<div css={styles.bottomBar}>
		<RoomStatus {...roomStatus} />
		<TrendBoard workNameTrend={workNameTrend} />
	</div>
)

export default memo(BottomBar)
