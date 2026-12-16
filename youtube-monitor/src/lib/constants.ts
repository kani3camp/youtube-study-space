export const roomConfigNames = ['PROD', 'DEV'] as const
export type RoomConfigName = (typeof roomConfigNames)[number]

export const parseRoomConfigName = (
	value: string | undefined,
): RoomConfigName => {
	if (value === 'PROD' || value === 'DEV') {
		return value
	}
	throw Error(`invalid NEXT_PUBLIC_ROOM_CONFIG: ${value?.toString()}`)
}

export const parseDebugFlag = (value: string | undefined): boolean => {
	if (value === 'true') {
		return true
	}
	if (value === 'false') {
		return false
	}
	throw Error(`invalid NEXT_PUBLIC_DEBUG: ${value?.toString()}`)
}

// NEXT_PUBLIC_* はビルド時にリテラルアクセスが置換されるため、直接参照する。
// 読み込み時に評価せず、利用時に検証する。
export const isDebugEnabled = (): boolean =>
	parseDebugFlag(process.env.NEXT_PUBLIC_DEBUG)

export const getRoomConfigName = (): RoomConfigName =>
	parseRoomConfigName(process.env.NEXT_PUBLIC_ROOM_CONFIG)

export const getBgmVolume = (): number => (isDebugEnabled() ? 0.1 : 0.3)

export const Constants = {
	screenWidth: 1920,
	screenHeight: 1080,
	sideBarWidth: 400,
	messageBarHeight: 80,
	chimeVolume: 0.7,
	chimeSingleFilePath: '/chime/chime1.mp3',
	chimeDoubleFilePath: '/chime/chime2.mp3',
	pagingIntervalSeconds: 8,
	// 着席者が0人の部屋（一般・メンバー限定とも）の表示時間。部屋は飛ばさず、空席の番号だけ短く見せる。
	emptyRoomPagingIntervalSeconds: 5,
}
