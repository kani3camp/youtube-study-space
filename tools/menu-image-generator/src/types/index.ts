/**
 * Firestoreのmenuコレクションのドキュメント型
 */
export type Menu = {
	/** ソートキー（文字列昇順でソート） */
	code: string
	/** メニュー名 */
	name: string
	/** 画像URL（SVG推奨） */
	image: string
}

/**
 * メニューアイテムとその番号（!order用）
 */
export type MenuItemWithNumber = Menu & {
	/** メニュー番号（1から始まる） */
	number: number
}

/**
 * メニューのページ用データ（docs-site/src/data/menu.json）の型。
 * 形と検査の正本は docs-site/src/menu/menu-data.ts。ここは書き出しに必要な分の写し。
 */
export const MENU_NAME_LOCALES = ['ja', 'en', 'ko', 'zh-Hant'] as const
export type MenuNameLocale = (typeof MENU_NAME_LOCALES)[number]

export type SiteMenuItem = {
	number: number
	code: string
	names: { ja: string } & Partial<Record<Exclude<MenuNameLocale, 'ja'>, string>>
	image: string
}

export type SiteMenuData = {
	schemaVersion: 1
	dataset: 'real' | 'sample'
	items: SiteMenuItem[]
}
