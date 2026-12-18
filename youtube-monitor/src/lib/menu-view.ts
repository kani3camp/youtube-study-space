import type { Menu } from '../types/api'
import type { MenuCatalog } from './menu-catalog'

/**
 * 配信画面が注文メニューをどこから読むか。サーバーが配信画面を返すときに決める（pages/index.tsx）。
 * - firestore: 一覧の取得先が設定されていない。今までどおり Firestore の `menu` を使う
 * - catalog: 一覧（menu.json）を使う。まだ一度も読めていなければ catalog は undefined
 */
export type MenuSourceState =
	| { mode: 'firestore' }
	| { mode: 'catalog'; catalog: MenuCatalog | undefined }

export type MenuView = {
	/** メニュー欄に出す品。一覧では販売中の品だけを、番号つきで出す。 */
	displayItems: Menu[]
	/** 席のアイコンを引く品。一覧では終了した品も含める（座っている席の絵は残す）。 */
	imageItems: Menu[]
}

const EMPTY: MenuView = { displayItems: [], imageItems: [] }

/**
 * 画面に出す注文メニューを決める。
 * 一覧を使う設定のときは、一覧が読めるまで何も出さず、Firestore の番号（並び順）が一時的にも表示されないようにする。
 */
export const resolveMenuView = (
	source: MenuSourceState,
	firestoreItems: Menu[],
): MenuView => {
	if (source.mode === 'firestore') {
		return { displayItems: firestoreItems, imageItems: firestoreItems }
	}
	if (!source.catalog) {
		return EMPTY
	}
	const all: Menu[] = source.catalog.items.map((item) => ({
		code: item.code,
		name: item.name,
		image: item.image,
		number: item.number,
	}))
	const onSale = source.catalog.items
		.map((item, index) => (item.onSale ? all[index] : undefined))
		.filter((item): item is Menu => item !== undefined)
	return { displayItems: onSale, imageItems: all }
}
