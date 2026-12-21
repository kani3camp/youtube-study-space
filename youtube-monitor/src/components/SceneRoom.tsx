import type { CSSProperties, FC, ReactNode } from 'react'
import { useMinuteOfDay } from '../hooks/use-minute-of-day'
import { useRoomScene } from '../hooks/use-room-scene'
import { ROOM_NIGHT_LIGHT } from '../lib/room-night-light'
import * as styles from '../styles/RoomScene.styles'
import { roomLayout } from '../styles/SeatsPage.styles'
import type { RoomLayout, RoomScene } from '../types/room-layout'
import SceneImage from './SceneImage'
import SeatLights from './SeatLights'

type SceneRoomProps = {
	scene: RoomScene
	/** 夜に部屋全体の弱い明かりを足すか。部屋の定義の night_light */
	nightLight: boolean
	roomShape: RoomLayout['room_shape']
	display: boolean
	/** 次に表示するページの場合はtrue。絵を先に読み込む。 */
	preload: boolean
	/** 人がいる席の、部屋の定義での id */
	occupiedSeatIds: ReadonlySet<number>
	style: CSSProperties
	/** 座席と仕切り。画像の読み込みが進んでも、座席は描画し直さない。 */
	children: ReactNode
}

/**
 * 3Dで描いた部屋。時刻の前後2枚を混ぜた絵に、人のいる席の灯りを重ね、その上に座席を置く。
 * nightLight の部屋は、夜に部屋全体の弱い明かりも足す。
 * 混ぜる濃さは1分ごとに変え、その間は描き直さない。
 */
const SceneRoom: FC<SceneRoomProps> = ({
	scene,
	nightLight,
	roomShape,
	display,
	preload,
	occupiedSeatIds,
	style,
	children,
}) => {
	// 絵は大きいため、表示中と次のページの分だけを持つ。
	const isUsed = display || preload
	const { view, frames, seatLights, images } = useRoomScene(
		isUsed ? scene : undefined,
		useMinuteOfDay(isUsed),
		display,
		occupiedSeatIds,
	)
	const lampLevel = view?.lampLevel ?? 0
	const opacityOf = (image: string): number => {
		if (image === view?.from) {
			return 1
		}
		return image === view?.to ? view.ratio : 0
	}

	return (
		<div
			css={[roomLayout, styles.plainRoom, view && styles.sceneRoom]}
			data-testid="scene-room"
			style={style}
		>
			<div
				css={styles.scene}
				data-testid="scene"
				style={{ visibility: view ? 'visible' : 'hidden' }}
			>
				{frames.map((image) => (
					<SceneImage
						key={image}
						css={styles.sceneBackground}
						src={image}
						width={roomShape.width}
						height={roomShape.height}
						fetchPriority="high"
						failures={images.failures}
						onSettle={images.onSettle}
						style={{ opacity: opacityOf(image) }}
					/>
				))}
				{nightLight && (
					<div
						css={styles.roomNightLight}
						data-testid="room-night-light"
						style={{
							opacity: ROOM_NIGHT_LIGHT.level * lampLevel,
							display: lampLevel > 0 ? 'block' : 'none',
						}}
					/>
				)}
				<div
					css={[styles.lamps, lampLevel < 1 && styles.dimmedLamps]}
					data-testid="lamps"
					style={
						lampLevel < 1
							? {
									opacity: lampLevel,
									display: lampLevel > 0 ? 'block' : 'none',
								}
							: undefined
					}
				>
					<SeatLights
						seatLights={seatLights}
						roomShape={roomShape}
						occupiedSeatIds={occupiedSeatIds}
						images={images}
					/>
				</div>
			</div>

			{children}
		</div>
	)
}

export default SceneRoom
