import { useTranslation } from 'next-i18next/pages'
import { type FC, memo, useMemo } from 'react'
import { layoutRoomDots } from '../lib/room-dots'
import { monitorColor } from '../styles/MonitorPalette.styles'
import * as styles from '../styles/RoomStatus.styles'
import { PeopleIcon, RoomIcon } from './MonitorIcons'

type RoomStatusProps = {
	numPeople: number
	/** 部屋ごとに、メンバー限定かどうか */
	memberOnlyPages: boolean[]
	currentPageIndex: number
}

/** 作業中の人数と、いま表示している部屋 */
const RoomStatus: FC<RoomStatusProps> = ({
	numPeople,
	memberOnlyPages,
	currentPageIndex,
}) => {
	const { t } = useTranslation()
	const dots = useMemo(
		() => layoutRoomDots(memberOnlyPages, currentPageIndex),
		[memberOnlyPages, currentPageIndex],
	)
	const [beforeNumber, afterNumber] = t('message.num_studying_people', {
		value: numPeople,
	}).split(numPeople.toString())

	return (
		<div css={styles.roomStatus}>
			<div css={styles.people}>
				<PeopleIcon />
				<div css={styles.peopleText}>
					{beforeNumber}
					<span css={styles.peopleNumber}>{numPeople}</span>
					{afterNumber}
				</div>
			</div>
			<div css={styles.room}>
				<RoomIcon />
				<div css={styles.dots}>
					{dots.map(({ isCurrent, widthPx, heightPx, gapPx }, index) => (
						<div
							// biome-ignore lint/suspicious/noArrayIndexKey: 点は部屋の順番そのものを表す
							key={index}
							data-testid="room-dot"
							aria-current={isCurrent || undefined}
							css={styles.dot}
							style={{
								width: widthPx,
								height: heightPx,
								marginLeft: gapPx,
								backgroundColor: monitorColor(isCurrent ? 'command' : 'track'),
							}}
						/>
					))}
				</div>
				<div css={styles.roomName}>
					<div>{t('message.room', { index: currentPageIndex + 1 })}</div>
					{memberOnlyPages[currentPageIndex] && (
						<div css={styles.memberOnly}>{t('member')}</div>
					)}
				</div>
			</div>
		</div>
	)
}

export default memo(RoomStatus)
