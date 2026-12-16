import type { Meta, StoryObj } from '@storybook/nextjs-vite'
import type { FC } from 'react'
import {
	ChatIcon,
	LeafIcon,
	MusicIcon,
	PencilIcon,
	PeopleIcon,
	RoomIcon,
	SendArrowIcon,
	TrendIcon,
} from '../components/MonitorIcons'
import { fontFamily } from '../lib/fonts'
import {
	type MonitorInkName,
	type MonitorSurfaceName,
	monitorSurfaceNames,
} from '../lib/monitor-palette'
import type { TextTone, TimeTheme } from '../lib/time-theme'
import {
	monitorColor,
	monitorPaletteRoot,
} from '../styles/MonitorPalette.styles'

const looks: [string, TimeTheme, TextTone][] = [
	['朝', 'dawn', 'dark'],
	['昼', 'day', 'dark'],
	['夕', 'sunset', 'dark'],
	['薄暮・前半', 'twilight', 'dark'],
	['薄暮・後半', 'twilight', 'light'],
	['夜', 'night', 'light'],
	['深夜', 'midnight', 'light'],
]

const textSamples: [MonitorSurfaceName, MonitorInkName, string][] = [
	['ground', 'ink', '見出し'],
	['ground', 'inkSub', '補足'],
	['surface', 'work', '作業'],
	['surface', 'break', '休憩'],
	['tint', 'command', '!order'],
	['card', 'task', '作業名'],
	['card', 'name', '名前'],
	['breakCard', 'breakInk', '休憩中'],
	['vacantCard', 'vacantInk', '!1'],
]

const PaletteStory: FC = () => (
	<div style={{ width: 1920, fontFamily }}>
		{looks.map(([label, timeTheme, textTone]) => (
			<div
				key={label}
				css={monitorPaletteRoot}
				data-time-theme={timeTheme}
				data-text-tone={textTone}
				style={{
					display: 'flex',
					alignItems: 'center',
					gap: 14,
					padding: '14px 20px',
					backgroundColor: monitorColor('ground'),
					color: monitorColor('ink'),
					fontSize: 18,
					fontWeight: 700,
				}}
			>
				<div style={{ width: 110 }}>{label}</div>
				{textSamples.map(([surface, ink, text]) => (
					<div
						key={`${surface}-${ink}`}
						style={{
							padding: '8px 12px',
							backgroundColor: monitorColor(surface),
							color: monitorColor(ink),
						}}
					>
						{text}
					</div>
				))}
				<PencilIcon />
				<LeafIcon />
				<ChatIcon />
				<div
					style={{
						display: 'flex',
						padding: 8,
						borderRadius: 999,
						backgroundColor: monitorColor('command'),
						color: monitorColor('commandInk'),
					}}
				>
					<SendArrowIcon />
				</div>
				<MusicIcon />
				<PeopleIcon />
				<RoomIcon />
				<TrendIcon />
				<div style={{ display: 'flex' }}>
					{monitorSurfaceNames.map((name) => (
						<div
							key={name}
							title={name}
							style={{
								width: 24,
								height: 40,
								backgroundColor: monitorColor(name),
							}}
						/>
					))}
				</div>
			</div>
		))}
	</div>
)

const meta = {
	title: '共通の色とアイコン',
	component: PaletteStory,
	parameters: { layout: 'fullscreen' },
} satisfies Meta<typeof PaletteStory>

export default meta

export const AllLooks: StoryObj<typeof meta> = { name: '7つの時間帯' }
