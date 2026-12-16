import { type RoomConfig, resolveRoomConfig, roomConfigs } from './rooms-config'

const seatCounts = (rooms: { seats: unknown[] }[]): number[] =>
	rooms.map((room) => room.seats.length)

const sum = (values: number[]): number =>
	values.reduce((total, value) => total + value, 0)

const roomCapacities = (config: RoomConfig) => {
	const rooms = resolveRoomConfig(config)
	return {
		general: {
			basicSeats: sum(seatCounts(rooms.generalBasicRooms)),
			temporaryRoomSeats: seatCounts(rooms.generalTemporaryRooms),
		},
		member: {
			basicSeats: sum(seatCounts(rooms.memberBasicRooms)),
			temporaryRoomSeats: seatCounts(rooms.memberTemporaryRooms),
		},
	}
}

// バックエンドは、部屋の定義から生成したこのファイルで希望席数を計算する。
// 部屋の定義を変えて失敗したら `pnpm generate:room-capacities` で更新し、差分をコミットする。
test('the backend room capacities are generated from the current room definitions', async () => {
	const capacities = Object.fromEntries(
		Object.entries(roomConfigs).map(([name, config]) => [
			name,
			roomCapacities(config),
		]),
	)
	await expect(`${JSON.stringify(capacities, null, 2)}\n`).toMatchFileSnapshot(
		'../../../system/core/seatcapacity/room-capacities.json',
	)
})
