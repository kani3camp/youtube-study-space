import type { FC, ReactNode } from 'react'
import * as styles from '../styles/Sidebar.styles'
import type { Menu } from '../types/api'
import Clock from './Clock'
import ColorBar from './ColorBar'
import MenuDisplay from './MenuDisplay'
import RecoveringErrorBoundary from './RecoveringErrorBoundary'
import Timer from './Timer'
import Usage from './Usage'

type SidebarProps = {
	menuItems: Menu[]
	/** BGM の再生と表示 */
	bgm: ReactNode
}

const Sidebar: FC<SidebarProps> = ({ menuItems, bgm }) => (
	<div css={styles.sidebar}>
		<div css={styles.sections}>
			<Clock />
			<Timer />
			<Usage />
			<RecoveringErrorBoundary name="menu">
				<MenuDisplay menuItems={menuItems} />
			</RecoveringErrorBoundary>
			<ColorBar />
		</div>
		<div css={styles.bgm}>{bgm}</div>
	</div>
)

export default Sidebar
