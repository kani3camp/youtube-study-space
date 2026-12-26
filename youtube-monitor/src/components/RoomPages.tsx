import { type FC, useMemo } from 'react'
import { mainContent } from '../styles/MainContent.styles'
import type { Seat, WorkNameTrend } from '../types/api'
import BottomBar from './BottomBar'
import RecoveringErrorBoundary from './RecoveringErrorBoundary'
import SeatsPage, { type LayoutPageProps } from './SeatsPage'

type RoomPagesProps = {
	pages: LayoutPageProps[]
	currentPageIndex: number
	/** 1つの部屋に固定して表示しているか */
	isPinned?: boolean
	/** 一般席とメンバー席を合わせた、入室中の全席 */
	seats: Seat[]
	workNameTrend: WorkNameTrend
	menuImageMap: Map<string, string>
}

/**
 * 部屋と下部バーの表示。購読と席数の制御は MainContent が行う。
 * 1つの席の異常でほかの部屋まで消えないよう、部屋ごとに例外を受け止める。
 */
const RoomPages: FC<RoomPagesProps> = ({
	pages,
	currentPageIndex,
	isPinned = false,
	seats,
	workNameTrend,
	menuImageMap,
}) => {
	const layoutPages = useMemo(
		() =>
			pages.map((page, index) => {
				const key = `${page.memberOnly ? 'member' : 'general'}-${page.firstSeatId}`
				return (
					<RecoveringErrorBoundary key={key} name={`room ${key}`}>
						<SeatsPage
							firstSeatId={page.firstSeatId}
							roomLayout={page.roomLayout}
							usedSeats={page.usedSeats}
							display={page.display}
							preload={index === (currentPageIndex + 1) % pages.length}
							// 時間を表示するのはメンバー席だけ。ふだんはページの切り替えで時間も進む。
							refreshEveryMinute={isPinned && page.display && page.memberOnly}
							memberOnly={page.memberOnly}
							menuImageMap={menuImageMap}
						/>
					</RecoveringErrorBoundary>
				)
			}),
		[pages, currentPageIndex, isPinned, menuImageMap],
	)

	const memberOnlyPages = useMemo(
		() => pages.map(({ memberOnly }) => memberOnly),
		[pages],
	)

	return (
		<div css={mainContent}>
			{layoutPages}
			<RecoveringErrorBoundary name="bottom bar">
				<BottomBar
					numPeople={seats.length}
					memberOnlyPages={memberOnlyPages}
					currentPageIndex={currentPageIndex}
					workNameTrend={workNameTrend}
				/>
			</RecoveringErrorBoundary>
		</div>
	)
}

export default RoomPages
