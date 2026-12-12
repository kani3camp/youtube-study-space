/** 点の列に使える幅（px）。部屋が増えたら点を小さくして、この幅に収める。 */
export const ROOM_DOTS_MAX_WIDTH_PX = 236

/** 一般ルームとメンバー限定ルームの間に足す隙間（px） */
export const ROOM_DOTS_GROUP_GAP_PX = 10

const MAX_UNIT_PX = 18
const DOT_RATIO = 0.667
const CURRENT_DOT_RATIO = 1.89
const GAP_RATIO = 0.333

export type RoomDot = {
	isCurrent: boolean
	widthPx: number
	heightPx: number
	/** 左隣の点との間隔 */
	gapPx: number
}

/** memberOnlyPages は、部屋ごとにメンバー限定かどうかを並べたもの。 */
export const layoutRoomDots = (
	memberOnlyPages: boolean[],
	currentPageIndex: number,
): RoomDot[] => {
	const ratioTotal =
		DOT_RATIO * (memberOnlyPages.length - 1) +
		CURRENT_DOT_RATIO +
		GAP_RATIO * (memberOnlyPages.length - 1)
	const unitPx = Math.min(
		MAX_UNIT_PX,
		(ROOM_DOTS_MAX_WIDTH_PX - ROOM_DOTS_GROUP_GAP_PX) / ratioTotal,
	)
	return memberOnlyPages.map((memberOnly, index) => {
		const isCurrent = index === currentPageIndex
		const startsMemberRooms =
			index > 0 && memberOnly && !memberOnlyPages[index - 1]
		return {
			isCurrent,
			widthPx: unitPx * (isCurrent ? CURRENT_DOT_RATIO : DOT_RATIO),
			heightPx: unitPx * DOT_RATIO,
			gapPx:
				(index > 0 ? unitPx * GAP_RATIO : 0) +
				(startsMemberRooms ? ROOM_DOTS_GROUP_GAP_PX : 0),
		}
	})
}
