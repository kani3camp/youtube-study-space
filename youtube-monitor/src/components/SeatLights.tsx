import type { FC } from 'react'
import type { SceneImagesState } from '../hooks/use-scene-images'
import * as styles from '../styles/RoomScene.styles'
import type { RoomLayout, SeatLight } from '../types/room-layout'
import SceneImage from './SceneImage'

type SeatLightsProps = {
	seatLights: SeatLight[]
	roomShape: RoomLayout['room_shape']
	/** 灯りをともす席の、部屋の定義での id */
	litSeatIds: ReadonlySet<number>
	images: SceneImagesState
}

const percent = (value: number, total: number): string =>
	`${(100 * value) / total}%`

/** 席の灯り。litSeatIds の席だけをともす。 */
const SeatLights: FC<SeatLightsProps> = ({
	seatLights,
	roomShape,
	litSeatIds,
	images: { isReady, results, failures, onSettle },
}) =>
	seatLights.map(({ seat_id, kind, image, x, y, width, height }) => {
		const isLoaded = results.get(image) === 'loaded'
		return (
			<SceneImage
				key={image}
				css={styles.seatLight}
				src={image}
				width={width}
				height={height}
				// 部屋を出すために待つ灯りを、ともさない席の灯りより先に読み込む。
				fetchPriority={litSeatIds.has(seat_id) ? 'high' : 'low'}
				failures={failures}
				onSettle={onSettle}
				data-testid={`seat-light-${seat_id}`}
				data-kind={kind}
				// 部屋を出した後に届いた灯りは、読み込み終えてからつけ始める。
				data-lit={litSeatIds.has(seat_id) && (isLoaded || !isReady)}
				data-animated={isReady && isLoaded}
				style={{
					left: percent(x, roomShape.width),
					top: percent(y, roomShape.height),
					width: percent(width, roomShape.width),
					height: percent(height, roomShape.height),
				}}
			/>
		)
	})

export default SeatLights
