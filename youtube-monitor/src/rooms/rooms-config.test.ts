import { roomRegistry } from './room-registry'
import { getAllRooms, resolveRoomConfig, roomConfigs } from './rooms-config'
import { runtimeRoomIds, runtimeRoomRegistry } from './runtime-room-registry'

test('runtime room layouts come from the shared room registry', () => {
	for (const roomId of runtimeRoomIds) {
		expect(runtimeRoomRegistry[roomId]).toBe(roomRegistry[roomId].layout)
	}
})

describe('roomConfigs', () => {
	// 席数の拡張は臨時ルームを順に足して行うため、どの構成にも席のある臨時ルームが要る。
	// メンバーシップが有効な間、/set_desired_max_seats はメンバー席 1 席以上を求めるため、
	// メンバーの基本ルームも 1 部屋以上要る。
	test.each(Object.entries(roomConfigs))(
		'%s: every room has seats, and basic and temporary rooms exist for both seat types',
		(_name, config) => {
			const rooms = resolveRoomConfig(config)
			expect(rooms.generalBasicRooms).not.toHaveLength(0)
			expect(rooms.memberBasicRooms).not.toHaveLength(0)
			expect(rooms.generalTemporaryRooms).not.toHaveLength(0)
			expect(rooms.memberTemporaryRooms).not.toHaveLength(0)
			for (const room of Object.values(rooms).flat()) {
				expect(room.seats.length).toBeGreaterThan(0)
			}
		},
	)
})

describe('getAllRooms', () => {
	afterEach(() => vi.unstubAllEnvs())

	test('follows NEXT_PUBLIC_ROOM_CONFIG on every call and caches per config name', () => {
		vi.stubEnv('NEXT_PUBLIC_ROOM_CONFIG', 'DEV')
		const dev = getAllRooms()
		expect(dev).toEqual(resolveRoomConfig(roomConfigs.DEV))
		expect(getAllRooms()).toBe(dev)

		vi.stubEnv('NEXT_PUBLIC_ROOM_CONFIG', 'PROD')
		const prod = getAllRooms()
		expect(prod).toEqual(resolveRoomConfig(roomConfigs.PROD))
		expect(prod).not.toBe(dev)

		vi.stubEnv('NEXT_PUBLIC_ROOM_CONFIG', 'DEV')
		expect(getAllRooms()).toBe(dev)
	})

	test('throws for an invalid config name', () => {
		vi.stubEnv('NEXT_PUBLIC_ROOM_CONFIG', 'INVALID')
		expect(() => getAllRooms()).toThrow('invalid NEXT_PUBLIC_ROOM_CONFIG')
	})
})
