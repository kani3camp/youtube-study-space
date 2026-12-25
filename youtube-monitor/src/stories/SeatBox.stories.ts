import type { Meta, StoryObj } from '@storybook/nextjs-vite'
import { Timestamp } from 'firebase/firestore'
import React from 'react'

import SeatBox, { type SeatProps } from '../components/SeatBox'
import { SeatState } from '../components/SeatsPage'
import { MonitorPaletteFrame } from '../dev/monitor-palette-frame'
import type { Seat, SeatAppearance } from '../types/api'

const defaultMenuImageMap = new Map<string, string>([
	['coffee', '/images/menu_default.svg'],
])

type SeatStoryProps = Omit<SeatProps, 'menuImageMap'>

const SeatBoxStory = (props: SeatStoryProps) =>
	React.createElement(
		MonitorPaletteFrame,
		null,
		React.createElement(SeatBox, {
			...props,
			menuImageMap: defaultMenuImageMap,
		}),
	)

const meta = {
	title: 'SeatBox',
	component: SeatBoxStory,
	parameters: {
		docs: {
			story: {
				inline: false,
				height: 'auto',
			},
		},
	},
	tags: ['autodocs'],
	argTypes: {},
} satisfies Meta<typeof SeatBoxStory>

export default meta
type Story = StoryObj<typeof meta>

const seatPosition = {
	x: 3,
	y: 3,
	rotate: 0,
}
const generalSeatShape = {
	widthPx: 140,
	heightPx: 100,
}
const memberSeatShape = {
	widthPx: 230,
	heightPx: 150,
}

const createV2Appearance = (
	overrides: Partial<SeatAppearance> = {},
): SeatAppearance => ({
	schema_version: 2,
	top_bar_color: '#9DFF7F',
	num_stars: 0,
	...overrides,
})

const createSeat = (overrides: Partial<Seat> = {}): Seat => {
	const now = Timestamp.now()

	const baseSeat = {
		seat_id: 1,
		user_id: 'user1',
		user_display_name: 'ユーザー名',
		work_name: '作業内容',
		entered_at: now,
		until: now,
		appearance: createV2Appearance({ num_stars: 5 }),
		menu_code: '',
		state: SeatState.Work,
		current_state_started_at: now,
		current_state_until: now,
		cumulative_work_sec: 60 * 60,
		daily_cumulative_work_sec: 60 * 60,
		user_profile_image_url: '/images/sample_profile.svg',
	} satisfies Seat

	return {
		...baseSeat,
		...overrides,
	}
}

const createBaseArgs = (
	overrides: Partial<SeatStoryProps> = {},
): SeatStoryProps => ({
	globalSeatId: 123,
	isUsed: false,
	memberOnly: false,
	hoursRemaining: 0,
	minutesRemaining: 10,
	hoursElapsed: 1,
	minutesElapsed: 63,
	elapsedRatio: 63 / 73,
	processingSeat: createSeat(),
	seatPosition,
	seatShape: generalSeatShape,
	...overrides,
})

export const Vacant: Story = {
	name: '一般席 空席',
	args: createBaseArgs(),
}

export const InUseNoWorkName: Story = {
	name: '一般席 作業名なし',
	args: createBaseArgs({
		isUsed: true,
		processingSeat: createSeat({
			work_name: '',
		}),
	}),
}

export const InUse: Story = {
	name: '一般席',
	args: createBaseArgs({
		isUsed: true,
		processingSeat: createSeat(),
	}),
}

export const InUseWithMenu: Story = {
	name: '一般席 メニューアイテム',
	args: createBaseArgs({
		isUsed: true,
		processingSeat: createSeat({
			menu_code: 'coffee',
		}),
	}),
}

export const InUseWithLongWorkName: Story = {
	name: '一般席 長い作業内容',
	args: createBaseArgs({
		isUsed: true,
		processingSeat: createSeat({
			work_name:
				'作業内容が長い場合はある程度までフォントサイズが自動調整されることを確認する',
		}),
	}),
}

export const InUseWithGreetingWorkName: Story = {
	name: '一般席 おかえりなさいませ',
	args: createBaseArgs({
		isUsed: true,
		processingSeat: createSeat({
			work_name: 'おかえりなさいませ👋',
		}),
	}),
}

export const InUseInBreak: Story = {
	name: '一般席 休憩中',
	args: createBaseArgs({
		isUsed: true,
		processingSeat: createSeat({
			work_name: '実装タスク',
			state: SeatState.Break,
		}),
	}),
}

export const V2GeneralBelow1000Hours: Story = {
	name: 'V2 一般席 1000h未満（★なし）',
	args: createBaseArgs({
		isUsed: true,
		processingSeat: createSeat({
			appearance: createV2Appearance({ num_stars: 0 }),
		}),
	}),
}

export const V2GeneralFavoriteColor: Story = {
	name: 'V2 一般席 1000h以上・FavoriteColor',
	args: createBaseArgs({
		isUsed: true,
		processingSeat: createSeat({
			appearance: createV2Appearance({
				top_bar_color: '#FF7FFF',
				num_stars: 2,
			}),
		}),
	}),
}

export const V2General1000Hours: Story = {
	name: 'V2 一般席 1000h以上',
	args: createBaseArgs({
		isUsed: true,
		processingSeat: createSeat({
			appearance: createV2Appearance({ num_stars: 1 }),
		}),
	}),
}

export const V2General2000Hours: Story = {
	name: 'V2 一般席 2000h以上',
	args: createBaseArgs({
		isUsed: true,
		processingSeat: createSeat({
			appearance: createV2Appearance({ num_stars: 2 }),
		}),
	}),
}

export const GeneralWithoutAppearance: Story = {
	name: '一般席 外見を読めない席',
	args: createBaseArgs({
		isUsed: true,
		processingSeat: createSeat({ appearance: null }),
	}),
}

export const MemberWithoutAppearance: Story = {
	name: 'メンバー席 外見を読めない席',
	args: createBaseArgs({
		isUsed: true,
		memberOnly: true,
		seatShape: memberSeatShape,
		processingSeat: createSeat({ appearance: null }),
	}),
}

export const VacantMember: Story = {
	name: 'メンバー席 空席',
	args: createBaseArgs({
		memberOnly: true,
		seatShape: memberSeatShape,
	}),
}

export const InUseNoWorkNameMember: Story = {
	name: 'メンバー席 作業名なし',
	args: createBaseArgs({
		isUsed: true,
		memberOnly: true,
		seatShape: memberSeatShape,
		processingSeat: createSeat({
			work_name: '',
		}),
	}),
}

export const InUseMember: Story = {
	name: 'メンバー席',
	args: createBaseArgs({
		isUsed: true,
		memberOnly: true,
		seatShape: memberSeatShape,
		processingSeat: createSeat({}),
	}),
}

export const InUseMemberWithTwoLinesWorkName: Story = {
	name: 'メンバー席 作業内容2行まで表示',
	args: createBaseArgs({
		isUsed: true,
		memberOnly: true,
		seatShape: memberSeatShape,
		processingSeat: createSeat({
			work_name: '作業内容は2行まで表示',
		}),
	}),
}

export const InUseMemberWithMenu: Story = {
	name: 'メンバー席 メニューアイテム',
	args: createBaseArgs({
		isUsed: true,
		memberOnly: true,
		seatShape: memberSeatShape,
		processingSeat: createSeat({
			menu_code: 'coffee',
			work_name: '執筆と資料確認',
		}),
	}),
}

export const InUseMemberInBreak: Story = {
	name: 'メンバー席 休憩中',
	args: createBaseArgs({
		isUsed: true,
		memberOnly: true,
		seatShape: memberSeatShape,
		processingSeat: createSeat({
			work_name: '実装タスク',
			state: SeatState.Break,
		}),
	}),
}

export const V2MemberFavoriteColor: Story = {
	name: 'V2 メンバー席 1000h以上・FavoriteColor',
	args: createBaseArgs({
		isUsed: true,
		memberOnly: true,
		seatShape: memberSeatShape,
		processingSeat: createSeat({
			appearance: createV2Appearance({
				top_bar_color: '#FF7FFF',
				num_stars: 2,
			}),
		}),
	}),
}

const previewFrameStyle = (seatShape: SeatProps['seatShape']) => ({
	position: 'relative' as const,
	width: `${seatShape.widthPx}px`,
	height: `${seatShape.heightPx}px`,
})

// ランク表示がオンだった利用者の席（ランク機能の終了前に保存された席のデータ）。
// 席の rank / rank-visible は表示に使わず、累計時間の色と★だけで描く（王冠は出ない）。
// 終了前に保存された席のデータは、型にはない rank・rank-visible を持つ。
const withLegacyRankFields = (
	appearance: SeatAppearance,
	rank: number,
): SeatAppearance =>
	({ ...appearance, rank, rank_visible: true }) as SeatAppearance

const legacyRankVisibleStars = [0, 0, 0, 0, 0, 1, 1, 2, 3, 5]
const legacyRankVisibleSeats = legacyRankVisibleStars.map((numStars, index) => {
	const seatId = index + 1
	return createBaseArgs({
		globalSeatId: seatId,
		isUsed: true,
		processingSeat: createSeat({
			seat_id: seatId,
			user_display_name: `サンプル${seatId.toString()}`,
			appearance: withLegacyRankFields(
				createV2Appearance({
					num_stars: numStars,
					top_bar_color:
						numStars > 0 ? '#FF7FFF' : index % 2 === 0 ? '#FFC880' : '#947FFF',
				}),
				seatId,
			),
		}),
		seatPosition: { x: 0, y: 0, rotate: 0 },
	})
})
const legacyRankVisibleMemberSeats = [0, 2].map((numStars, index) =>
	createBaseArgs({
		globalSeatId: 20 + index,
		isUsed: true,
		memberOnly: true,
		seatShape: memberSeatShape,
		processingSeat: createSeat({
			seat_id: 1 + index,
			user_display_name: `メンバーサンプル${(index + 1).toString()}`,
			appearance: withLegacyRankFields(
				createV2Appearance({
					num_stars: numStars,
					top_bar_color: numStars > 0 ? '#FF7FFF' : '#C880FF',
				}),
				10,
			),
		}),
		seatPosition: { x: 0, y: 0, rotate: 0 },
	}),
)

export const V2RankVisibleLegacyData: Story = {
	name: 'V2 ランク表示オンだった席（終了前のデータ）',
	args: createBaseArgs(),
	render: () =>
		React.createElement(
			'div',
			{ style: { display: 'flex', flexDirection: 'column', gap: '16px' } },
			React.createElement(
				'div',
				{
					style: {
						display: 'grid',
						gridTemplateColumns: 'repeat(5, 140px)',
						gap: '16px',
					},
				},
				...legacyRankVisibleSeats.map((args) =>
					React.createElement(
						'div',
						{
							key: args.globalSeatId,
							style: previewFrameStyle(generalSeatShape),
						},
						React.createElement(SeatBoxStory, args),
					),
				),
			),
			React.createElement(
				'div',
				{ style: { display: 'flex', gap: '16px' } },
				...legacyRankVisibleMemberSeats.map((args) =>
					React.createElement(
						'div',
						{
							key: args.globalSeatId,
							style: previewFrameStyle(memberSeatShape),
						},
						React.createElement(SeatBoxStory, args),
					),
				),
			),
		),
}
