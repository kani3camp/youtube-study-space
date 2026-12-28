import { getRoomConfigName, type RoomConfigName } from '../lib/constants'
import type { RoomLayout } from '../types/room-layout'
import {
	type RuntimeRoomId,
	runtimeRoomRegistry,
} from './runtime-room-registry'

export type RoomConfig = {
	readonly generalBasicRooms: readonly RuntimeRoomId[]
	readonly generalTemporaryRooms: readonly RuntimeRoomId[]
	readonly memberBasicRooms: readonly RuntimeRoomId[]
	readonly memberTemporaryRooms: readonly RuntimeRoomId[]
}

export type ResolvedRoomConfig = {
	readonly [K in keyof RoomConfig]: RoomLayout[]
}

export const roomConfigs = {
	PROD: {
		generalBasicRooms: [
			'chabio2',
			'camp',
			'cafeRainy',
			'anonymous1',
			'freepik8',
			'moonNight1',
			'moonNight2',
			'cafeWinterNight',
		],
		generalTemporaryRooms: [
			'camp',
			'chabio1',
			'freepik3',
			'cafeRainy',
			'freepik5',
			'freepik8',
			'freepik7',
			'moonNight1',
			'moonNight2',
		],
		memberBasicRooms: [
			'bookOffice',
			'bookOffice2',
			'memberBoxRooms2',
			'memberBoxRooms3',
			'memberIllustratedRoom1',
		],
		memberTemporaryRooms: [
			'bookOffice',
			'bookOffice2',
			'memberBoxRooms2',
			'memberBoxRooms3',
			'memberIllustratedRoom1',
		],
	},
	DEV: {
		// sculptureHall・flowerMarket・pinkCourtyard・airportLounge・grandLibrary は、本番で使うかが決まるまでテスト配信で確かめるために足している。決まったら外す。
		generalBasicRooms: [
			'cafeWinterNight',
			'moonNight2',
			'sailLoft',
			'sculptureHall',
			'flowerMarket',
			'pinkCourtyard',
			'airportLounge',
			'grandLibrary',
		],
		generalTemporaryRooms: ['cafeWinterNight', 'moonNight2', 'sailLoft'],
		// DEV のテスト配信のメンバー限定ルームは、Bot を DEV_TREAT_ALL_CHAT_AS_MEMBERS=true で起動したときだけ、オーナー以外も入室できる。
		// 起動していない間はオーナー以外が入室できないため、いつも使う基本ルームは 1 部屋だけにする。rainStudy・forestRetreat・snowLodge は、本番で使うかが決まるまでテスト配信で確かめるために足している。決まったら外す。
		// 0 部屋にはしない: メンバーシップが有効な間、/set_desired_max_seats は 1 席以上を求める。
		memberBasicRooms: ['bookOffice', 'rainStudy', 'forestRetreat', 'snowLodge'],
		// NOTE: この順番は、PROD の基本の席数（一般152・メンバー46）を DEV の構成から作れないようにするためのもの。
		// 作れてしまうと、Bot の SEAT_CONTROL_ROOM_CONFIG の環境の取り違えを、席数から見つけられない。
		memberTemporaryRooms: ['bookOffice2', 'bookOffice'],
	},
} as const satisfies Record<RoomConfigName, RoomConfig>

const roomConfigCategories = [
	'generalBasicRooms',
	'memberBasicRooms',
	'generalTemporaryRooms',
	'memberTemporaryRooms',
] as const satisfies readonly (keyof RoomConfig)[]

export function validateRoomConfig(config: RoomConfig): void {
	for (const category of roomConfigCategories) {
		const roomIds = config[category]
		if (new Set(roomIds).size !== roomIds.length) {
			throw new Error(`duplicate Room ID in ${category}`)
		}
		for (const roomId of roomIds) {
			if (!(roomId in runtimeRoomRegistry)) {
				throw new Error(`unknown Room ID in ${category}: ${roomId}`)
			}
		}
	}
}

for (const config of Object.values(roomConfigs)) {
	validateRoomConfig(config)
}

export const resolveRoomConfig = (config: RoomConfig): ResolvedRoomConfig => {
	validateRoomConfig(config)
	return {
		generalBasicRooms: config.generalBasicRooms.map(
			(roomId) => runtimeRoomRegistry[roomId],
		),
		generalTemporaryRooms: config.generalTemporaryRooms.map(
			(roomId) => runtimeRoomRegistry[roomId],
		),
		memberBasicRooms: config.memberBasicRooms.map(
			(roomId) => runtimeRoomRegistry[roomId],
		),
		memberTemporaryRooms: config.memberTemporaryRooms.map(
			(roomId) => runtimeRoomRegistry[roomId],
		),
	}
}

const allRoomsCache: Partial<Record<RoomConfigName, ResolvedRoomConfig>> = {}

/**
 * NEXT_PUBLIC_ROOM_CONFIG で選ばれたルーム構成を返す。
 * 設定名は呼び出しごとに評価し、解決結果だけを設定名ごとにキャッシュする。
 */
export const getAllRooms = (): ResolvedRoomConfig => {
	const name = getRoomConfigName()
	allRoomsCache[name] ??= resolveRoomConfig(roomConfigs[name])
	return allRoomsCache[name]
}

export const numSeatsInGeneralAllBasicRooms = (): number =>
	getAllRooms().generalBasicRooms.reduce(
		(count, room) => count + room.seats.length,
		0,
	)

export const numSeatsInMemberAllBasicRooms = (): number =>
	getAllRooms().memberBasicRooms.reduce(
		(count, room) => count + room.seats.length,
		0,
	)
