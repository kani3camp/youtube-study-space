import { type FC, useEffect, useMemo, useReducer } from 'react'
import { Constants } from '../lib/constants'
import { getElapsedRatio } from '../lib/seat-time'
import * as styles from '../styles/SeatsPage.styles'
import type { Seat, SeatState as SeatStateValue } from '../types/api'
import type { RoomLayout } from '../types/room-layout'
import RetryingImage from './RetryingImage'
import SceneRoom from './SceneRoom'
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

type SeatsPageProps = LayoutPageProps & {
	/** 次に表示するページの場合はtrue。3Dで描いた部屋の絵を先に読み込む。 */
	preload?: boolean
	/** 1分ごとに描き直し、経過・残り時間を進める。ページが切り替わらない表示で使う。 */
	refreshEveryMinute?: boolean
}

const SeatsPage: FC<SeatsPageProps> = ({
	roomLayout,
	usedSeats,
	firstSeatId,
	display,
	memberOnly,
	menuImageMap,
	preload = false,
	refreshEveryMinute = false,
}) => {
	const [, refresh] = useReducer((count: number) => count + 1, 0)
	useEffect(() => {
		if (!refreshEveryMinute) {
			return
		}
		const id = setInterval(refresh, 60_000)
		return () => {
			clearInterval(id)
		}
	}, [refreshEveryMinute])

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
			(roomLayout.scene ?? roomLayout).seats.map((seat) => ({
				x: (100 * seat.x) / roomLayout.room_shape.width,
				y: (100 * seat.y) / roomLayout.room_shape.height,
				rotate: seat.rotate,
			})),
		[roomLayout],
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

	const roomStyle = display
		? {
				display: 'block',
				width: roomShape.widthPx,
				height: roomShape.heightPx,
			}
		: {
				display: 'none',
			}

	if (roomLayout.scene) {
		return (
			<SceneRoom
				scene={roomLayout.scene}
				nightLight={roomLayout.night_light === true}
				roomShape={roomLayout.room_shape}
				display={display}
				preload={preload}
				occupiedSeatIds={
					new Set(
						usedSeats.map(
							({ seat_id }) => roomLayout.seats[seat_id - firstSeatId]?.id,
						),
					)
				}
				style={roomStyle}
			>
				{seatList}

				{partitionList}
			</SceneRoom>
		)
	}

	return (
		<div css={styles.roomLayout} style={roomStyle}>
			{roomLayout.floor_image && (
				<>
					<RetryingImage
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
