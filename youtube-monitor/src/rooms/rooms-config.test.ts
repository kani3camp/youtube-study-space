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

// 席番号は一般席の基本ルームを先頭から順に数えるため、既存の部屋の前に部屋を挟むと、
// 着席中の人の席番号と部屋の対応がずれる。部屋を足すときは末尾に足す。
test('PROD general basic rooms keep their order and seat counts, and winter cafe is appended last', () => {
	const rooms = roomConfigs.PROD.generalBasicRooms
	expect(rooms.slice(0, 7)).toEqual([
		'chabio2',
		'camp',
		'cafeRainy',
		'anonymous1',
		'freepik8',
		'moonNight1',
		'moonNight2',
	])
	expect(rooms.slice(7)).toEqual(['cafeWinterNight'])
	expect(
		resolveRoomConfig(roomConfigs.PROD).generalBasicRooms.map(
			(room) => room.seats.length,
		),
	).toEqual([42, 9, 11, 39, 12, 12, 12, 15])
})

test('PROD member basic rooms keep their order and seat counts, and snow lodge is appended last', () => {
	const rooms = roomConfigs.PROD.memberBasicRooms
	expect(rooms.slice(0, 5)).toEqual([
		'bookOffice',
		'bookOffice2',
		'memberBoxRooms2',
		'memberBoxRooms3',
		'memberIllustratedRoom1',
	])
	expect(rooms.slice(5)).toEqual(['snowLodge'])
	expect(
		resolveRoomConfig(roomConfigs.PROD).memberBasicRooms.map(
			(room) => room.seats.length,
		),
	).toEqual([8, 7, 10, 9, 12, 5])
})

// 季節の部屋は、定義と画像を次の季節のために残し、部屋の構成からだけ外す。
test('Christmas train stays registered but is not used by any room configuration', () => {
	expect(runtimeRoomIds).toContain('christmasTrain')
	for (const config of Object.values(roomConfigs)) {
		expect(Object.values(config).flat()).not.toContain('christmasTrain')
	}
})

test.each(['sailLoft', 'rainStudy', 'sculptureHall', 'forestRetreat'])(
	'PROD does not use %s, which is tried only in DEV',
	(roomId) => {
		expect(Object.values(roomConfigs.PROD).flat()).not.toContain(roomId)
	},
)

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
