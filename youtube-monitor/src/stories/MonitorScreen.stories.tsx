import type { Meta, StoryObj } from '@storybook/nextjs-vite'
import { type FC, useMemo } from 'react'
import BgmLabel from '../components/BgmLabel'
import MonitorScreen from '../components/MonitorScreen'
import RoomPages from '../components/RoomPages'
import {
	createCrowdedPages,
	createRoomPages,
	emptyTrend,
	type FixtureRoomName,
	fixtureMenuImageMap,
	fixtureMenuItems,
	fixtureRoomNames,
	fixtureTrend,
	longestGenreTrend,
	longNameMenuItems,
	longNameTrend,
	overlongNameMenuItems,
	threeDigitMenuItems,
} from '../dev/monitor-fixtures'
import { startStoryClock } from '../dev/story-clock'
import type { TextTone, TimeTheme } from '../lib/time-theme'

type MonitorStoryProps = {
	timeTheme: TimeTheme
	textTone: TextTone
	/** 見本を表示する時刻（時差なし）。タイマーの作業・休憩もこの時刻で決まる。 */
	startsAt: string
	room: FixtureRoomName
	/**
	 * 臨時ルームも1つずつ全部開いたときに表示する部屋（0始まり、29部屋まで）。
	 * 指定すると room は使わない。
	 */
	crowdedPageIndex?: number
	trend?: 'normal' | 'long' | 'longest' | 'empty'
	longText?: boolean
	/** メニュー欄の見本。未指定は Firestore の menu と同じ、並び順の番号。 */
	menu?: keyof typeof menus
}

const trends = {
	normal: fixtureTrend,
	long: longNameTrend,
	longest: longestGenreTrend,
	empty: emptyTrend,
}

/** 一覧（menu.json）から読んだときの見本。番号は一覧に明記された値で、販売中が0件なら空。 */
const menus = {
	threeDigits: threeDigitMenuItems,
	overlongNames: overlongNameMenuItems,
	nothingOnSale: [],
}

const MonitorStory: FC<MonitorStoryProps> = ({
	timeTheme,
	textTone,
	startsAt,
	room,
	crowdedPageIndex,
	trend = 'normal',
	longText = false,
	menu,
}) => {
	// 席の入室・退室時刻は見本の時計から作るため、時刻を変えたときも作り直す。
	// biome-ignore lint/correctness/useExhaustiveDependencies: startsAt は現在時刻を通して結果を変える
	const roomPages = useMemo(
		() =>
			crowdedPageIndex === undefined
				? createRoomPages(room ?? meta.args.room)
				: createCrowdedPages(crowdedPageIndex),
		[room, crowdedPageIndex, startsAt],
	)
	return (
		<MonitorScreen
			// 時間帯や時刻を選び直したら、30秒の変化を待たずに変わり終えた画面を見せる。
			key={`${timeTheme}-${textTone}-${startsAt}`}
			presentation={{ timeTheme, textTone, contrastBridge: false }}
			menuItems={
				menu ? menus[menu] : longText ? longNameMenuItems : fixtureMenuItems
			}
			bgm={
				longText ? (
					<BgmLabel
						title="Rainy Afternoon at the Old Library"
						artist="The Long Name Lo-fi Orchestra"
					/>
				) : (
					<BgmLabel title="BGM TITLE" artist="BGM ARTIST" />
				)
			}
			rooms={
				<RoomPages
					{...roomPages}
					workNameTrend={trends[trend]}
					menuImageMap={fixtureMenuImageMap}
				/>
			}
		/>
	)
}

const meta = {
	title: '配信画面',
	component: MonitorStory,
	parameters: { layout: 'fullscreen' },
	args: {
		timeTheme: 'day',
		textTone: 'dark',
		startsAt: '2026-12-12T10:27:20',
		room: 'cafeRainy',
	},
	argTypes: {
		room: { control: 'select', options: fixtureRoomNames },
		trend: { control: 'select', options: Object.keys(trends) },
		menu: { control: 'select', options: [undefined, ...Object.keys(menus)] },
		crowdedPageIndex: {
			control: { type: 'number', min: 0, max: 28, step: 1 },
		},
	},
	beforeEach: ({ args }) => startStoryClock(args.startsAt),
} satisfies Meta<typeof MonitorStory>

export default meta
type Story = StoryObj<typeof meta>

export const Day: Story = { name: '昼' }

export const Break: Story = {
	name: '休憩時間',
	args: { startsAt: '2026-12-12T10:42:20' },
}

export const Dawn: Story = {
	name: '朝',
	args: { timeTheme: 'dawn', startsAt: '2026-12-12T06:07:20' },
}

export const Sunset: Story = {
	name: '夕',
	args: { timeTheme: 'sunset', startsAt: '2026-12-12T16:27:20' },
}

export const TwilightEarly: Story = {
	name: '薄暮・前半',
	args: { timeTheme: 'twilight', startsAt: '2026-12-12T18:22:20' },
}

export const TwilightLate: Story = {
	name: '薄暮・後半',
	args: {
		timeTheme: 'twilight',
		textTone: 'light',
		startsAt: '2026-12-12T18:52:20',
		room: 'moonNight1',
	},
}

export const Night: Story = {
	name: '夜',
	args: {
		timeTheme: 'night',
		textTone: 'light',
		startsAt: '2026-12-12T20:37:20',
		room: 'moonNight1',
	},
}

export const Midnight: Story = {
	name: '深夜',
	args: {
		timeTheme: 'midnight',
		textTone: 'light',
		startsAt: '2026-12-13T01:37:20',
		room: 'moonNight1',
	},
}

export const WinterCafe: Story = {
	name: '冬の夜カフェ',
	args: { room: 'cafeWinterNight' },
}

export const WinterCafeNight: Story = {
	name: '冬の夜カフェ・夜',
	args: {
		timeTheme: 'night',
		textTone: 'light',
		startsAt: '2026-12-12T20:37:20',
		room: 'cafeWinterNight',
	},
}

export const WinterCafeFull: Story = {
	name: '冬の夜カフェ・全席着席',
	args: {
		timeTheme: 'night',
		textTone: 'light',
		startsAt: '2026-12-12T20:37:20',
		crowdedPageIndex: 7,
		trend: 'long',
		longText: true,
	},
}

export const ChristmasTrain: Story = {
	name: 'クリスマスの列車',
	args: { room: 'christmasTrain' },
}

export const ChristmasTrainNight: Story = {
	name: 'クリスマスの列車・夜',
	args: {
		timeTheme: 'night',
		textTone: 'light',
		startsAt: '2026-12-12T20:37:20',
		room: 'christmasTrain',
	},
}

export const ChristmasTrainFull: Story = {
	name: 'クリスマスの列車・全席着席',
	args: {
		timeTheme: 'night',
		textTone: 'light',
		startsAt: '2026-12-12T20:37:20',
		crowdedPageIndex: 4,
		trend: 'long',
		longText: true,
	},
}

export const BreakMenus: Story = {
	name: '注文した人の休憩',
	args: { room: 'cafeRainyBreakMenus' },
}

export const MemberRoom: Story = {
	name: 'メンバー限定ルーム',
	args: { room: 'bookOffice' },
}

export const LargeRoom: Story = {
	name: '大部屋',
	args: { room: 'chabio2' },
}

export const CrowdedGeneral: Story = {
	name: '混雑時・一般ルーム（29部屋、長い文字）',
	args: { crowdedPageIndex: 8, trend: 'longest', longText: true },
}

export const CrowdedMember: Story = {
	name: '混雑時・メンバー限定ルーム（29部屋、長い文字、夜）',
	args: {
		timeTheme: 'night',
		textTone: 'light',
		startsAt: '2026-12-12T20:37:20',
		crowdedPageIndex: 22,
		trend: 'long',
		longText: true,
	},
}

export const EmptyTrend: Story = {
	name: '作業トレンドの集計前',
	args: { trend: 'empty' },
}

export const MenuThreeDigitNumbers: Story = {
	name: 'メニュー欄・3桁の番号（一覧の番号）',
	args: { menu: 'threeDigits' },
}

export const MenuOverlongNames: Story = {
	name: 'メニュー欄・長い品名（一覧の番号）',
	args: { menu: 'overlongNames' },
}

export const MenuNothingOnSale: Story = {
	name: 'メニュー欄・販売中0件（一覧の番号）',
	args: { menu: 'nothingOnSale' },
}
