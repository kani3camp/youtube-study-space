import { roomConfigNames } from '../lib/constants'
import { getRoomGalleryEntries, roomConfigCategoryOrder } from './room-gallery'
import { type RoomId, roomRegistry } from './room-registry'
import {
	type RoomConfig,
	roomConfigs,
	validateRoomConfig,
} from './rooms-config'

test('room config categories do not contain duplicate room IDs', () => {
	const configWithDuplicate: RoomConfig = {
		...roomConfigs.PROD,
		generalBasicRooms: ['chabio2', 'chabio2'],
	}

	expect(() => validateRoomConfig(configWithDuplicate)).toThrow(
		'duplicate Room ID in generalBasicRooms',
	)
})

test.each(roomConfigNames)(
	'%s marks configured rooms as enabled',
	(configName) => {
		const entries = getRoomGalleryEntries(configName)
		const enabledIds = new Set<RoomId>(
			roomConfigCategoryOrder.flatMap(
				(category) => roomConfigs[configName][category],
			),
		)

		for (const entry of entries) {
			expect(entry.enabled).toBe(enabledIds.has(entry.id))
		}
	},
)

test('gallery entries include each registered room once and keep enabled rooms first', () => {
	const entries = getRoomGalleryEntries('PROD')

	expect(entries).toHaveLength(Object.keys(roomRegistry).length)
	expect(new Set(entries.map((entry) => entry.id)).size).toBe(entries.length)
	expect(entries.findIndex((entry) => !entry.enabled)).toBeGreaterThan(
		entries.findIndex((entry) => entry.enabled),
	)
})

test('gallery sorting follows the configured room order and registry order for other rooms', () => {
	const entries = getRoomGalleryEntries('PROD')
	const enabledIds = entries
		.filter((entry) => entry.enabled)
		.map((entry) => entry.id)
	const expectedEnabledIds = roomConfigCategoryOrder
		.flatMap((category) => roomConfigs.PROD[category])
		.filter((roomId, index, roomIds) => roomIds.indexOf(roomId) === index)

	expect(enabledIds).toEqual(expectedEnabledIds)
})
