import { type RoomId, roomRegistry } from './room-registry'

/** 実行時の部屋構成で選べる、単一の roomRegistry 上の Room ID。 */
export const runtimeRoomIds = [
	'chabio2',
	'camp',
	'cafeRainy',
	'anonymous1',
	'freepik8',
	'moonNight1',
	'moonNight2',
	'cafeWinterNight',
	'christmasTrain',
	'sailLoft',
	'sculptureHall',
	'flowerMarket',
	'pinkCourtyard',
	'airportLounge',
	'grandLibrary',
	'chabio1',
	'freepik3',
	'freepik5',
	'freepik7',
	'bookOffice',
	'bookOffice2',
	'memberBoxRooms2',
	'memberBoxRooms3',
	'resortSea',
	'memberIllustratedRoomSpring',
	'memberIllustratedRoom1',
	'rainStudy',
	'forestRetreat',
	'snowLodge',
] as const satisfies readonly RoomId[]

export type RuntimeRoomId = (typeof runtimeRoomIds)[number]
type RuntimeRoomRegistry = {
	readonly [K in RuntimeRoomId]: (typeof roomRegistry)[K]['layout']
}

export const runtimeRoomRegistry = Object.fromEntries(
	runtimeRoomIds.map((roomId) => [roomId, roomRegistry[roomId].layout]),
) as RuntimeRoomRegistry
