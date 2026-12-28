import type { Meta, StoryObj } from '@storybook/nextjs-vite'
import { type FC, useMemo } from 'react'
import BgmLabel from '../components/BgmLabel'
import MonitorScreen from '../components/MonitorScreen'
import RoomPages from '../components/RoomPages'
import {
	createOccupancyPages,
	fixtureMenuImageMap,
	fixtureMenuItems,
	fixtureTrend,
	isMemberRoom,
} from '../dev/monitor-fixtures'
import { sampleSceneRoom } from '../dev/sample-scene-room'
import { startStoryClock } from '../dev/story-clock'
import { FixedMinuteOfDayContext } from '../hooks/use-minute-of-day'
import { getMinuteOfDay, resolveThemePresentation } from '../lib/time-theme'
import type { RoomLayout, RoomScene } from '../types/room-layout'

const layouts = import.meta.glob<Record<string, RoomLayout>>(
	'../rooms/layouts/*.ts',
	{ eager: true },
)
const scenes = import.meta.glob<{ scene: RoomScene }>('../rooms/scenes/*.ts', {
	eager: true,
})

/**
 * 架空の見本と、絵を取り込んだ部屋。名前は定義のファイル名。
 * 取り込んだだけで、定義がまだ使っていない絵も確認できる。
 */
const sampleRoom = { roomLayout: sampleSceneRoom, memberOnly: false }
const rooms = new Map([
	['sample', sampleRoom],
	...Object.entries(scenes).map(([scenePath, { scene }]) => {
		const layoutPath = scenePath.replace('/scenes/', '/layouts/')
		const name = scenePath.replace(/^.*\/|\.ts$/g, '')
		const layout = Object.values(layouts[layoutPath])[0]
		return [
			name,
			{
				roomLayout: { ...layout, scene },
				memberOnly: isMemberRoom(layout),
			},
		] as const
	}),
])

const maxPeople = Math.max(
	...[...rooms.values()].map(({ roomLayout }) => roomLayout.seats.length),
)

const times = [
	'00:00',
	'04:40',
	'05:15',
	'05:45',
	'06:30',
	'08:00',
	'10:30',
	'15:00',
	'16:15',
	'17:15',
	'17:45',
	'18:15',
	'19:00',
	'19:30',
	'22:00',
] as const

type RoomSceneStoryProps = {
	/**
	 * 日本時間の時刻。表示したまま変えると、時計が進んだときの動きを確認できる。
	 * 見本は文字を読みやすくする中間の色を通らないため、途中の文字は本番より読みにくい。
	 */
	time: (typeof times)[number]
	/** 定義のファイル名。sample は架空の見本 */
	room: string
	people: number
	/**
	 * メンバー席として出すか。夜の灯りは、一般席では全席、メンバー席では人のいる席だけにつく。
	 * 選ばなければ、本番の構成での出し方に合わせる。
	 */
	memberOnly?: boolean
}

const RoomSceneStory: FC<RoomSceneStoryProps> = ({
	time,
	room,
	people,
	memberOnly,
}) => {
	const date = new Date(`2026-12-12T${time}:00+09:00`)
	const roomPages = useMemo(() => {
		const { roomLayout, memberOnly: isMember } = rooms.get(room) ?? sampleRoom
		return createOccupancyPages(roomLayout, memberOnly ?? isMember, people)
	}, [room, people, memberOnly])
	return (
		<MonitorScreen
			presentation={{
				...resolveThemePresentation(date, undefined, undefined, false),
				contrastBridge: false,
			}}
			menuItems={fixtureMenuItems}
			bgm={<BgmLabel title="BGM TITLE" artist="BGM ARTIST" />}
			rooms={
				<FixedMinuteOfDayContext.Provider value={getMinuteOfDay(date)}>
					<RoomPages
						{...roomPages}
						workNameTrend={fixtureTrend}
						menuImageMap={fixtureMenuImageMap}
					/>
				</FixedMinuteOfDayContext.Provider>
			}
		/>
	)
}

const meta = {
	title: '3Dで描いた部屋',
	component: RoomSceneStory,
	parameters: { layout: 'fullscreen' },
	args: { time: '10:30', room: 'sample', people: 3 },
	argTypes: {
		time: { control: 'select', options: times },
		room: { control: 'select', options: [...rooms.keys()] },
		people: { control: { type: 'number', min: 0, max: maxPeople, step: 1 } },
		memberOnly: { control: 'boolean' },
	},
	beforeEach: ({ args }) => startStoryClock(`2026-12-12T${args.time}:20`),
} satisfies Meta<typeof RoomSceneStory>

export default meta
type Story = StoryObj<typeof meta>

export const Dawn: Story = { name: '明け方 5:45', args: { time: '05:45' } }
export const Day: Story = { name: '昼 10:30' }
export const Sunset: Story = { name: '夕方 17:15', args: { time: '17:15' } }
export const Dusk: Story = { name: '日没後 18:15', args: { time: '18:15' } }
export const NightGeneral: Story = {
	name: '夜 22:00 一般席',
	args: { time: '22:00', memberOnly: false },
}
export const NightMember: Story = {
	name: '夜 22:00 メンバー席',
	args: { time: '22:00', memberOnly: true },
}
