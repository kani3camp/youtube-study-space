import type { FC, ReactNode } from 'react'
import type { TextTone, TimeTheme } from '../lib/time-theme'
import { monitorPaletteRoot } from '../styles/MonitorPalette.styles'

type MonitorPaletteFrameProps = {
	timeTheme?: TimeTheme
	textTone?: TextTone
	children?: ReactNode
}

/** 画面の一部だけを表示する見本に、指定した時間帯の色を渡す。 */
export const MonitorPaletteFrame: FC<MonitorPaletteFrameProps> = ({
	timeTheme = 'day',
	textTone = 'dark',
	children,
}) => (
	<div
		css={monitorPaletteRoot}
		data-time-theme={timeTheme}
		data-text-tone={textTone}
	>
		{children}
	</div>
)
