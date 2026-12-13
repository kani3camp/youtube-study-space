import type { FC, SVGProps } from 'react'
import { monitorColor } from '../styles/MonitorPalette.styles'

/**
 * 配信画面で共有するアイコン。輪郭線を付けず、icon と iconSub の2色、
 * または文字色（currentColor）とその半透明で塗る。
 * 意味は必ず隣の文字で伝えるため、読み上げの対象から外す。
 */

type MonitorIconProps = {
	/** 幅（px）。高さは絵柄の縦横比から決まる。 */
	width?: number
}

const primary = monitorColor('icon')
const secondary = monitorColor('iconSub')

const IconSvg: FC<
	SVGProps<SVGSVGElement> & {
		viewWidth: number
		viewHeight: number
		width: number
	}
> = ({ viewWidth, viewHeight, width, children, ...rest }) => (
	<svg
		{...rest}
		viewBox={`0 0 ${viewWidth} ${viewHeight}`}
		width={width}
		height={(width * viewHeight) / viewWidth}
		aria-hidden="true"
		style={{ flex: 'none' }}
	>
		{children}
	</svg>
)

/** 作業中 */
export const PencilIcon: FC<MonitorIconProps> = ({ width = 30 }) => (
	<IconSvg viewWidth={32} viewHeight={32} width={width} overflow="visible">
		<g transform="rotate(43 16 16)" fill="currentColor">
			<path
				fillOpacity="0.5"
				d="M11.8 1a3.2 3.2 0 0 1 3.2-3.2h2A3.2 3.2 0 0 1 20.2 1v1.6h-8.4z"
			/>
			<path d="M11.8 4h8.4v19.5h-8.4z" />
			<path
				fillOpacity="0.5"
				d="M11.8 24.9h8.4L17.3 33.4a1.4 1.4 0 0 1-2.6 0z"
			/>
		</g>
	</IconSvg>
)

/** 休憩中 */
export const LeafIcon: FC<MonitorIconProps> = ({ width = 31 }) => (
	<IconSvg viewWidth={32} viewHeight={32} width={width}>
		<path
			fill="currentColor"
			fillRule="evenodd"
			d="M28.5 3.5C13 3.5 5 9.5 5 18.2 5 23.8 9 27.5 14.2 27.5 24 27.5 28.5 18 28.5 3.5zM10.6 24.4L20.6 11.6 22.4 13 12.6 25.6z"
		/>
		<path
			d="M4.5 29.5L9 24.5"
			stroke="currentColor"
			strokeWidth="3.2"
			strokeLinecap="round"
		/>
	</IconSvg>
)

/** チャットで参加 */
export const ChatIcon: FC<MonitorIconProps> = ({ width = 38 }) => (
	<IconSvg viewWidth={38} viewHeight={36} width={width}>
		<path
			fill={monitorColor('command')}
			d="M8 2h22a7 7 0 0 1 7 7v11a7 7 0 0 1-7 7H18l-7.4 6.3c-1 .8-2.4.2-2.4-1.1V27H8a7 7 0 0 1-7-7V9a7 7 0 0 1 7-7z"
		/>
		<g fill={monitorColor('surface')}>
			<circle cx="11" cy="14.5" r="2.5" />
			<circle cx="19" cy="14.5" r="2.5" />
			<circle cx="27" cy="14.5" r="2.5" />
		</g>
	</IconSvg>
)

/** 送信 */
export const SendArrowIcon: FC<MonitorIconProps> = ({ width = 26 }) => (
	<IconSvg
		viewWidth={24}
		viewHeight={24}
		width={width}
		fill="none"
		stroke="currentColor"
		strokeWidth="2.8"
		strokeLinecap="round"
		strokeLinejoin="round"
	>
		<path d="M12 19V5" />
		<path d="M6 11l6-6 6 6" />
	</IconSvg>
)

/** BGM */
export const MusicIcon: FC<MonitorIconProps> = ({ width = 38 }) => (
	<IconSvg viewWidth={36} viewHeight={36} width={width}>
		<path
			fill="none"
			stroke={primary}
			strokeWidth="4"
			strokeLinecap="round"
			strokeLinejoin="round"
			d="M13 27V9L30 5v18"
		/>
		<path stroke={primary} strokeWidth="5" d="M13 11.5L30 7.5" />
		<ellipse cx="9" cy="27.5" rx="6" ry="5" fill={primary} />
		<ellipse cx="26" cy="23.5" rx="6" ry="5" fill={secondary} />
	</IconSvg>
)

/** 作業中の人数 */
export const PeopleIcon: FC<MonitorIconProps> = ({ width = 44 }) => (
	<IconSvg viewWidth={44} viewHeight={37} width={width}>
		<g fill={secondary}>
			<circle cx="31.5" cy="11" r="6.5" />
			<path d="M21 33c0-8 4-12.5 10.5-12.5S42 25 42 32c0 1.8-1 2.8-2.8 2.8H23z" />
		</g>
		{/* 手前の人の周りを背景色で抜き、重なった2人を見分けられるようにする。 */}
		<g
			fill={primary}
			stroke={monitorColor('ground')}
			strokeWidth="5"
			strokeLinejoin="round"
			paintOrder="stroke"
		>
			<circle cx="16" cy="9.5" r="7.5" />
			<path d="M2.5 31.5C2.5 23.5 8 19.5 16 19.5s13.5 4 13.5 12c0 2.2-1.2 3.3-3.3 3.3H5.8c-2.1 0-3.3-1.1-3.3-3.3z" />
		</g>
	</IconSvg>
)

/** ルーム */
export const RoomIcon: FC<MonitorIconProps> = ({ width = 33 }) => (
	<IconSvg viewWidth={32} viewHeight={32} width={width}>
		<path
			fill={primary}
			d="M13.7 3.3a3.7 3.7 0 0 1 4.6 0l10.6 8.5A3.7 3.7 0 0 1 30.3 14.7V25.5a4.5 4.5 0 0 1-4.5 4.5H6.2a4.5 4.5 0 0 1-4.5-4.5V14.7a3.7 3.7 0 0 1 1.4-2.9z"
		/>
		<path fill={secondary} d="M11.8 30v-7.8a4.2 4.2 0 0 1 8.4 0V30z" />
	</IconSvg>
)

/** 作業トレンド */
export const BookIcon: FC<MonitorIconProps> = ({ width = 34 }) => (
	<IconSvg viewWidth={34} viewHeight={28} width={width}>
		<path
			fill={primary}
			d="M16 5C12.5 2.5 8.3 1.7 4 1.8A2.3 2.3 0 0 0 1.7 4.1v16.6A2.3 2.3 0 0 0 4 23c4.3 0 8.4.8 12 3.3z"
		/>
		<path
			fill={secondary}
			d="M18 5c3.5-2.5 7.7-3.3 12-3.2a2.3 2.3 0 0 1 2.3 2.3v16.6A2.3 2.3 0 0 1 30 23c-4.3 0-8.4.8-12 3.3z"
		/>
	</IconSvg>
)
