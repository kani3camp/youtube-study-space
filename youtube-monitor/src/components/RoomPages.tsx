import { type FC, useMemo } from 'react'
import { mainContent } from '../styles/MainContent.styles'
import type { Seat, WorkNameTrend } from '../types/api'
import BottomBar from './BottomBar'
import SeatsPage, { type LayoutPageProps } from './SeatsPage'

type RoomPagesProps = {
	pages: LayoutPageProps[]
	currentPageIndex: number
	/** 一般席とメンバー席を合わせた、入室中の全席 */
	seats: Seat[]
	workNameTrend: WorkNameTrend
	menuImageMap: Map<string, string>
}

/** 部屋と下部バーの表示。購読と席数の制御は MainContent が行う。 */
const RoomPages: FC<RoomPagesProps> = ({
	pages,
	currentPageIndex,
	seats,
	workNameTrend,
	menuImageMap,
}) => {
	const layoutPages = useMemo(
		() =>
			pages.map((page, index) => (
				<SeatsPage
					key={`${page.memberOnly ? 'member' : 'general'}-${page.firstSeatId}`}
					firstSeatId={page.firstSeatId}
					roomLayout={page.roomLayout}
					usedSeats={page.usedSeats}
					display={page.display}
					preload={index === (currentPageIndex + 1) % pages.length}
					memberOnly={page.memberOnly}
					menuImageMap={menuImageMap}
				/>
			)),
		[pages, currentPageIndex, menuImageMap],
	)

	const memberOnlyPages = useMemo(
		() => pages.map(({ memberOnly }) => memberOnly),
		[pages],
	)

	return (
		<div css={mainContent}>
			{layoutPages}
			<BottomBar
				numPeople={seats.length}
				memberOnlyPages={memberOnlyPages}
				currentPageIndex={currentPageIndex}
				workNameTrend={workNameTrend}
			/>
		</div>
	)
}

export default RoomPages
