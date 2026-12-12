import { type FC, useMemo } from 'react'
import { mainContent } from '../styles/MainContent.styles'
import type { Seat, WorkNameTrend } from '../types/api'
import Message from './Message'
import SeatsPage, { type LayoutPageProps } from './SeatsPage'
import TickerBoard from './TickerBoard'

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
			pages.map((page) => (
				<SeatsPage
					key={`${page.memberOnly ? 'member' : 'general'}-${page.firstSeatId}`}
					firstSeatId={page.firstSeatId}
					roomLayout={page.roomLayout}
					usedSeats={page.usedSeats}
					display={page.display}
					memberOnly={page.memberOnly}
					menuImageMap={menuImageMap}
				/>
			)),
		[pages, menuImageMap],
	)

	const message = useMemo(
		() => (
			<Message
				currentPageIndex={currentPageIndex}
				currentPagesLength={pages.length}
				currentPageIsMember={
					currentPageIndex < pages.length
						? pages[currentPageIndex].memberOnly
						: false
				}
				seats={seats}
			/>
		),
		[currentPageIndex, seats, pages],
	)

	const ticker = useMemo(
		() => <TickerBoard workNameTrend={workNameTrend} />,
		[workNameTrend],
	)

	return (
		<div css={mainContent}>
			{layoutPages}
			{message}
			{ticker}
		</div>
	)
}

export default RoomPages
