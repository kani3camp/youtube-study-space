import type { Meta, StoryObj } from '@storybook/nextjs-vite'
import { type FC, useMemo } from 'react'
import BgmLabel from '../components/BgmLabel'
import MonitorScreen from '../components/MonitorScreen'
import RoomPages from '../components/RoomPages'
import {
	createRoomPages,
	fixtureMenuImageMap,
	fixtureMenuItems,
	guideTrend,
} from '../dev/monitor-fixtures'
import { startStoryClock } from '../dev/story-clock'

/**
 * docs-site の「画面の見方」に載せる画面写真の元。
 * 配信と同じ 1920 × 1080 の画面に、本文の番号と対応する目印を重ねる。
 * 撮り方は docs-site/README.md を参照する。
 */

type GuideMarker = {
	/** 本文の番号 */
	n: number
	/** 目印の中心。画面の左上を原点とする px */
	x: number
	y: number
}

type ScreenGuideProps = {
	room: 'guideGeneral' | 'guideMember'
	markers: GuideMarker[]
}

const MARKER_SIZE_PX = 44

const markerStyle = (x: number, y: number) =>
	({
		position: 'absolute',
		left: x - MARKER_SIZE_PX / 2,
		top: y - MARKER_SIZE_PX / 2,
		width: MARKER_SIZE_PX,
		height: MARKER_SIZE_PX,
		display: 'flex',
		alignItems: 'center',
		justifyContent: 'center',
		boxSizing: 'border-box',
		borderRadius: '50%',
		border: '4px solid #ffffff',
		backgroundColor: '#d6246e',
		boxShadow: '0 2px 8px rgba(0, 0, 0, 0.45)',
		color: '#ffffff',
		fontFamily: 'sans-serif',
		fontSize: 26,
		fontWeight: 800,
		lineHeight: 1,
	}) as const

const ScreenGuide: FC<ScreenGuideProps> = ({ room, markers }) => {
	const roomPages = useMemo(() => createRoomPages(room), [room])
	return (
		<div style={{ position: 'relative', width: 1920, height: 1080 }}>
			<MonitorScreen
				presentation={{
					timeTheme: 'day',
					textTone: 'dark',
					contrastBridge: false,
				}}
				menuItems={fixtureMenuItems}
				bgm={<BgmLabel title="Sample Track" artist="Sample Artist" />}
				rooms={
					<RoomPages
						{...roomPages}
						workNameTrend={guideTrend}
						menuImageMap={fixtureMenuImageMap}
					/>
				}
			/>
			{markers.map(({ n, x, y }) => (
				<div key={n} style={markerStyle(x, y)}>
					{n}
				</div>
			))}
		</div>
	)
}

const meta = {
	title: 'ドキュメント用の画面写真',
	component: ScreenGuide,
	parameters: { layout: 'fullscreen' },
	args: { room: 'guideGeneral', markers: [] },
	beforeEach: () => startStoryClock('2026-12-12T10:27:20'),
} satisfies Meta<typeof ScreenGuide>

export default meta
type Story = StoryObj<typeof meta>

/** 目印なし。README の画像に使う。 */
export const Plain: Story = { name: '目印なし（一般ルーム）' }

export const Overview: Story = {
	name: '全体',
	args: {
		markers: [
			{ n: 1, x: 60, y: 60 },
			{ n: 2, x: 1514, y: 270 },
			{ n: 3, x: 730, y: 1040 },
		],
	},
}

/** 空席、色、休憩中、注文した品 */
export const GeneralSeats: Story = {
	name: '一般ルームの席',
	args: {
		markers: [
			{ n: 1, x: 610, y: 489 },
			{ n: 2, x: 775, y: 380 },
			{ n: 3, x: 1062, y: 515 },
			{ n: 4, x: 760, y: 700 },
		],
	},
}

/** ランクと★ */
export const GeneralSeatsBadges: Story = {
	name: '一般ルームの席（ランクと★）',
	args: {
		markers: [
			{ n: 1, x: 600, y: 547 },
			{ n: 2, x: 425, y: 625 },
		],
	},
}

export const MemberSeats: Story = {
	name: 'メンバー限定ルームの席',
	args: {
		room: 'guideMember',
		markers: [
			{ n: 1, x: 435, y: 340 },
			{ n: 2, x: 268, y: 308 },
			{ n: 3, x: 255, y: 503 },
			{ n: 4, x: 95, y: 503 },
		],
	},
}

export const Sidebar: Story = {
	name: '右側',
	args: {
		markers: [
			{ n: 1, x: 1514, y: 45 },
			{ n: 2, x: 1514, y: 270 },
			{ n: 3, x: 1514, y: 490 },
			{ n: 4, x: 1514, y: 650 },
			{ n: 5, x: 1514, y: 905 },
			{ n: 6, x: 1514, y: 1045 },
		],
	},
}

export const BottomBar: Story = {
	name: '下側',
	args: {
		markers: [
			{ n: 1, x: 62, y: 1002 },
			{ n: 2, x: 310, y: 1002 },
			{ n: 3, x: 800, y: 1002 },
		],
	},
}
