import type { Menu } from '../types/api'
import type { MenuCatalog, MenuCatalogItem } from './menu-catalog'
import { type MenuSourceState, resolveMenuView } from './menu-view'

const catalogItem = (
	number: number,
	onSale: boolean,
	overrides: Partial<MenuCatalogItem> = {},
): MenuCatalogItem => ({
	number,
	code: `item-${number}`,
	name: `品${number}`,
	image: `https://images.example.com/item-${number}.svg`,
	onSale,
	...overrides,
})
const catalog = (...items: MenuCatalogItem[]): MenuCatalog => ({ items })

const firestoreItems: Menu[] = [
	{ code: 'a', name: 'ア', image: '/images/a.svg' },
	{ code: 'b', name: 'イ', image: '' },
]

describe('resolveMenuView', () => {
	test('uses the Firestore menu as it is when no catalog URL is configured', () => {
		const view = resolveMenuView({ mode: 'firestore' }, firestoreItems)
		expect(view.displayItems).toBe(firestoreItems)
		expect(view.imageItems).toBe(firestoreItems)
		// 番号は付けない（メニュー欄が並び順から数える）。
		expect(view.displayItems.every((item) => item.number === undefined)).toBe(
			true,
		)
	})

	test('shows nothing, and never the Firestore numbering, while a configured catalog has never been read', () => {
		const view = resolveMenuView(
			{ mode: 'catalog', catalog: undefined },
			firestoreItems,
		)
		expect(view).toEqual({ displayItems: [], imageItems: [] })
	})

	test('lists only on-sale items with their written numbers, and keeps ended items for seat icons', () => {
		const source: MenuSourceState = {
			mode: 'catalog',
			catalog: catalog(
				catalogItem(3, true),
				catalogItem(32, false),
				catalogItem(40, true),
				catalogItem(116, true),
			),
		}
		const view = resolveMenuView(source, firestoreItems)
		expect(view.displayItems.map((item) => [item.number, item.code])).toEqual([
			[3, 'item-3'],
			[40, 'item-40'],
			[116, 'item-116'],
		])
		expect(view.imageItems.map((item) => item.code)).toEqual([
			'item-3',
			'item-32',
			'item-40',
			'item-116',
		])
		expect(view.displayItems[0]).toEqual({
			code: 'item-3',
			name: '品3',
			image: 'https://images.example.com/item-3.svg',
			number: 3,
		})
	})

	test('an empty menu column is the correct state when nothing is on sale, and seat icons remain', () => {
		const view = resolveMenuView(
			{ mode: 'catalog', catalog: catalog(catalogItem(1, false)) },
			firestoreItems,
		)
		expect(view.displayItems).toEqual([])
		expect(view.imageItems.map((item) => item.code)).toEqual(['item-1'])
	})
})
