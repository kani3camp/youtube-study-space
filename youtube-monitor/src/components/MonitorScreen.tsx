import type { FC, ReactNode } from 'react'
import { useBridgeExit } from '../hooks/use-bridge-exit'
import type { ActiveThemePresentation } from '../hooks/use-time-theme'
import { themedRoot } from '../styles/AmbientFrame.styles'
import { monitorPaletteRoot } from '../styles/MonitorPalette.styles'
import { monitorScreen } from '../styles/MonitorScreen.styles'
import type { Menu } from '../types/api'
import AmbientFrame from './AmbientFrame'
import BackgroundImage from './BackgroundImage'
import Clock from './Clock'
import ColorBar from './ColorBar'
import MenuDisplay from './MenuDisplay'
import Timer from './Timer'
import Usage from './Usage'

type MonitorScreenProps = {
	presentation: ActiveThemePresentation
	menuItems: Menu[]
	/** BGM の再生と表示 */
	bgm: ReactNode
	/** 部屋と下部バー */
	rooms: ReactNode
}

/**
 * 配信画面の全体の組み立て。データの取得と音声の再生は呼び出し側が渡すため、
 * 実環境につながない見本も同じ画面を描画できる。
 */
const MonitorScreen: FC<MonitorScreenProps> = ({
	presentation: { timeTheme, textTone, contrastBridge },
	menuItems,
	bgm,
	rooms,
}) => {
	const bridgeExit = useBridgeExit(contrastBridge)
	return (
		<div
			css={[themedRoot, monitorPaletteRoot, monitorScreen]}
			data-time-theme={timeTheme}
			data-text-tone={textTone}
			data-contrast-bridge={contrastBridge ? 'true' : undefined}
			data-bridge-exit={bridgeExit ? 'true' : undefined}
		>
			<BackgroundImage />
			{bgm}
			<Clock />
			<Usage />
			<MenuDisplay menuItems={menuItems} />
			<Timer />
			<ColorBar />
			{rooms}
			<AmbientFrame />
		</div>
	)
}

export default MonitorScreen
