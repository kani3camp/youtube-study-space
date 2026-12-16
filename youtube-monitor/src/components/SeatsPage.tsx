import Image from 'next/image'
import { type FC, useMemo } from 'react'
import { Constants } from '../lib/constants'
import { getElapsedRatio } from '../lib/seat-time'
import * as styles from '../styles/SeatsPage.styles'
import type { Seat, SeatState as SeatStateValue } from '../types/api'
import type { RoomLayout } from '../types/room-layout'
import SeatBox from './SeatBox'

export type LayoutPageProps = {
	roomLayout: RoomLayout
	usedSeats: Seat[]
	firstSeatId: number
	display: boolean // 表示するページの場合はtrue、それ以外はfalse
	memberOnly: boolean
	menuImageMap: Map<string, string>
}

export const SeatState = {
	Work: 'work',
	Break: 'break',
} as const satisfies Record<string, SeatStateValue>

const SeatsPage: FC<LayoutPageProps> = ({
	roomLayout,
	usedSeats,
	firstSeatId,
	display,
	memberOnly,
	menuImageMap,
}) => {
	const roomShape = useMemo(() => {
		const frameWidth = Constants.screenWidth - Constants.sideBarWidth
		const frameHeight = Constants.screenHeight - Constants.messageBarHeight
		const frameRatio = frameWidth / frameHeight
		const roomShapeRatio =
			roomLayout.room_shape.width / roomLayout.room_shape.height

		return roomShapeRatio >= frameRatio
			? {
					widthPx: frameWidth,
					heightPx: frameWidth / roomShapeRatio,
				}
			: {
					widthPx: frameHeight * roomShapeRatio,
					heightPx: frameHeight,
				}
	}, [roomLayout.room_shape])

	const scale = roomShape.widthPx / roomLayout.room_shape.width
	const seatShape = useMemo(
		() => ({
			widthPx: roomLayout.seat_shape.width * scale,
			heightPx: roomLayout.seat_shape.height * scale,
		}),
		[roomLayout.seat_shape, scale],
	)
	const seatPositions = useMemo(
		() =>
			roomLayout.seats.map((seat) => ({
				x: (100 * seat.x) / roomLayout.room_shape.width,
				y: (100 * seat.y) / roomLayout.room_shape.height,
				rotate: seat.rotate,
			})),
		[roomLayout.room_shape, roomLayout.seats],
	)
	const partitionShapes = useMemo(
		() =>
			roomLayout.partitions.map((partition) => {
				let widthPercent = 0
				let heightPercent = 0
				for (const shape of roomLayout.partition_shapes) {
					if (shape.name === partition.shape_type) {
						widthPercent = (100 * shape.width) / roomLayout.room_shape.width
						heightPercent = (100 * shape.height) / roomLayout.room_shape.height
					}
				}
				return { widthPercent, heightPercent }
			}),
		[roomLayout.partition_shapes, roomLayout.partitions, roomLayout.room_shape],
	)

	// ページ切替のたびに経過時間も更新する。空席には別席の利用者情報を渡さない。
	const seatList = roomLayout.seats.map((_seat, index) => {
		const globalSeatId = firstSeatId + index
		const processingSeat = usedSeats.find(
			(seat) => seat.seat_id === globalSeatId,
		)
		const isUsed = processingSeat !== undefined
		const minutesElapsed = processingSeat
			? Math.floor(
					(Date.now() - processingSeat.entered_at.toMillis()) / 1000 / 60,
				)
			: 0
		const hoursElapsed = processingSeat ? Math.floor(minutesElapsed / 60) : 0
		const minutesRemaining = processingSeat
			? Math.floor((processingSeat.until.toMillis() - Date.now()) / 1000 / 60)
			: 0
		const hoursRemaining = processingSeat
			? Math.floor(minutesRemaining / 60)
			: 0
		const elapsedRatio = processingSeat
			? getElapsedRatio(
					processingSeat.entered_at.toMillis(),
					processingSeat.until.toMillis(),
					Date.now(),
				)
			: 0

		return (
			<SeatBox
				key={globalSeatId}
				globalSeatId={globalSeatId}
				isUsed={isUsed}
				memberOnly={memberOnly}
				processingSeat={processingSeat}
				seatPosition={seatPositions[index]}
				seatShape={seatShape}
				minutesElapsed={minutesElapsed}
				hoursElapsed={hoursElapsed}
				minutesRemaining={minutesRemaining}
				hoursRemaining={hoursRemaining}
				elapsedRatio={elapsedRatio}
				menuImageMap={menuImageMap}
			/>
		)
	})

	const partitionList = roomLayout.partitions.map((partition, index) => (
		<div
			key={partition.id}
			css={styles.partition}
			style={{
				left: `${(100 * partition.x) / roomLayout.room_shape.width}%`,
				top: `${(100 * partition.y) / roomLayout.room_shape.height}%`,
				width: `${partitionShapes[index].widthPercent}%`,
				height: `${partitionShapes[index].heightPercent}%`,
			}}
		/>
	))

	return (
		<div
			css={styles.roomLayout}
			style={
				display
					? {
							display: 'block',
							width: roomShape.widthPx,
							height: roomShape.heightPx,
						}
					: {
							display: 'none',
						}
			}
		>
			{roomLayout.floor_image && (
				<>
					<Image
						alt="room image"
						css={styles.roomImage}
						src={roomLayout.floor_image}
						width={roomShape.widthPx}
						height={roomShape.heightPx}
						priority={true}
					/>
					<div css={styles.roomShade} />
				</>
			)}

			{seatList}

			{partitionList}
		</div>
	)
}

export default SeatsPage
