import { type FC, useEffect, useMemo, useReducer } from 'react'
import { Constants } from '../lib/constants'
import { getSeatTimes } from '../lib/seat-time'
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

	const now = Date.now()
	// ページ切替のたびに経過時間も更新する。空席には別席の利用者情報を渡さない。
	const seatList = roomLayout.seats.map((_seat, index) => {
		const globalSeatId = firstSeatId + index
		const processingSeat = usedSeats.find(
			(seat) => seat.seat_id === globalSeatId,
		)
		const isUsed = processingSeat !== undefined

		return (
			<SeatBox
				key={globalSeatId}
				globalSeatId={globalSeatId}
				isUsed={isUsed}
				memberOnly={memberOnly}
				processingSeat={processingSeat}
				seatPosition={seatPositions[index]}
				seatShape={seatShape}
				{...getSeatTimes(processingSeat, now)}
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
		// 同じ部屋を一般席にもメンバー席にも使えるため、部屋の定義ではなく出し方で分ける。
		// 一般席は入退室によらず全席をともし、メンバー席は人のいる席だけをともす。
		const litSeatIds = new Set(
			memberOnly
				? usedSeats.map(
						({ seat_id }) => roomLayout.seats[seat_id - firstSeatId]?.id,
					)
				: roomLayout.seats.map(({ id }) => id),
		)
		return (
			<SceneRoom
				scene={roomLayout.scene}
				nightLight={roomLayout.night_light === true}
				roomShape={roomLayout.room_shape}
				display={display}
				preload={preload}
				litSeatIds={litSeatIds}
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
