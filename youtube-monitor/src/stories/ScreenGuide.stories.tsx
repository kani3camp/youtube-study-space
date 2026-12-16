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

/** 目印の大きさ（直径 px）。全体図は、縮小して読む画面でも番号が読める大きさにする。 */
const MARKER_SIZE_PX = 44
const OVERVIEW_MARKER_SIZE_PX = 110

/** 全体図で、番号が指す範囲を囲む枠。画面の左上を原点とする px */
type GuideFrame = { x: number; y: number; width: number; height: number }

type ScreenGuideProps = {
	room: 'guideGeneral' | 'guideMember'
	markers: GuideMarker[]
	markerSizePx?: number
	frames?: GuideFrame[]
}

const MARKER_COLOR = '#d6246e'

const markerStyle = (x: number, y: number, sizePx: number) =>
	({
		position: 'absolute',
		left: x - sizePx / 2,
		top: y - sizePx / 2,
		width: sizePx,
		height: sizePx,
		display: 'flex',
		alignItems: 'center',
		justifyContent: 'center',
		boxSizing: 'border-box',
		borderRadius: '50%',
		border: `${Math.round(sizePx / 11)}px solid #ffffff`,
		backgroundColor: MARKER_COLOR,
		boxShadow: '0 2px 8px rgba(0, 0, 0, 0.45)',
		color: '#ffffff',
		fontFamily: 'sans-serif',
		fontSize: Math.round(sizePx * 0.6),
		fontWeight: 800,
		lineHeight: 1,
	}) as const

const frameStyle = ({ x, y, width, height }: GuideFrame) =>
	({
		position: 'absolute',
		left: x,
		top: y,
		width,
		height,
		boxSizing: 'border-box',
		border: `8px solid ${MARKER_COLOR}`,
		borderRadius: 12,
		boxShadow: '0 0 0 3px #ffffff inset',
	}) as const

const ScreenGuide: FC<ScreenGuideProps> = ({
	room,
	markers,
	markerSizePx = MARKER_SIZE_PX,
	frames = [],
}) => {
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
			{frames.map((frame) => (
				<div key={`${frame.x}-${frame.y}`} style={frameStyle(frame)} />
			))}
			{markers.map(({ n, x, y }) => (
				<div key={n} style={markerStyle(x, y, markerSizePx)}>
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
		markerSizePx: OVERVIEW_MARKER_SIZE_PX,
		frames: [
			{ x: 0, y: 0, width: 1520, height: 1000 },
			{ x: 1520, y: 0, width: 400, height: 1080 },
			{ x: 0, y: 1000, width: 1520, height: 80 },
		],
		markers: [
			{ n: 1, x: 90, y: 90 },
			{ n: 2, x: 1590, y: 425 },
			{ n: 3, x: 1440, y: 1030 },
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

/** 左から、座ってからの時間、自動退室までの残り時間、空席 */
export const MemberSeats: Story = {
	name: 'メンバー限定ルームの席',
	args: {
		room: 'guideMember',
		markers: [
			{ n: 1, x: 95, y: 503 },
			{ n: 2, x: 255, y: 503 },
			{ n: 3, x: 435, y: 340 },
		],
	},
}

/** 上半分は 1〜3、下半分は 4〜6 を、それぞれ別の写真に切り出す。 */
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
		],
	},
}
