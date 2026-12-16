import {
	MENU_NAME_LOCALES,
	type SiteMenuData,
	type SiteMenuItem,
} from '../types'

/** サイトの絵を置くディレクトリ（サイトのルートからの相対パス） */
export const SITE_IMAGE_DIR = 'img/menu'

/** 書き出しの入力になる1品。絵は取り込み済みで、ファイル名だけを持つ。 */
export type SourceMenuItem = {
	code: string
	/** 日本語の名前（Firestoreの name） */
	name: string
	/** SITE_IMAGE_DIR の下のファイル名 */
	imageFile: string
}

export type MenuChanges = {
	added: string[]
	removed: string[]
	renumbered: { code: string; from: number; to: number }[]
	/** 日本語名が変わった品。外国語の名前が古くなっていないか確認する対象。 */
	renamed: { code: string; from: string; to: string }[]
}

/** 現行システム（bot・配信画面）と同じく、codeの文字列昇順に並べる */
function compareCode(a: string, b: string): number {
	if (a < b) return -1
	if (a > b) return 1
	return 0
}

/**
 * 絵のファイル名を決める。codeに使えない文字は `_` にする。
 * 変換で別々のcodeが同じ名前になるときは、気づけるよう呼び出し側で検出する。
 */
export function imageFileName(code: string, extension: string): string {
	return `${code.replace(/[^A-Za-z0-9_-]/g, '_')}.${extension}`
}

/**
 * 書き出しデータを組み立てる。
 *
 * - 番号は、現行システムの規則（codeの昇順で1から）どおりに振り、データへ明記する。
 * - 日本語の名前と絵は入力（Firestore）が正本。外国語の名前は、前回のデータに
 *   手で書かれたものをcodeで引き継ぐ。入力にない品の名前は残さない。
 */
export function buildMenuData(
	dataset: SiteMenuData['dataset'],
	items: SourceMenuItem[],
	previous: SiteMenuData | null,
): { data: SiteMenuData; changes: MenuChanges } {
	const sorted = [...items].sort((a, b) => compareCode(a.code, b.code))

	const seenCodes = new Set<string>()
	const seenFiles = new Map<string, string>()
	for (const item of sorted) {
		if (seenCodes.has(item.code)) {
			throw new Error(`codeが重複しています: ${item.code}`)
		}
		seenCodes.add(item.code)
		const other = seenFiles.get(item.imageFile)
		if (other !== undefined) {
			throw new Error(
				`絵のファイル名が重なります: ${other} と ${item.code} (${item.imageFile})`,
			)
		}
		seenFiles.set(item.imageFile, item.code)
	}

	const previousByCode = new Map<string, SiteMenuItem>(
		(previous?.items ?? []).map((item) => [item.code, item]),
	)

	const outItems: SiteMenuItem[] = sorted.map((item, index) => {
		const names: SiteMenuItem['names'] = { ja: item.name }
		const previousNames = previousByCode.get(item.code)?.names
		for (const locale of MENU_NAME_LOCALES) {
			if (locale === 'ja') continue
			const name = previousNames?.[locale]
			if (name) names[locale] = name
		}
		return {
			number: index + 1,
			code: item.code,
			names,
			image: `${SITE_IMAGE_DIR}/${item.imageFile}`,
		}
	})

	const changes: MenuChanges = {
		added: outItems
			.filter((item) => !previousByCode.has(item.code))
			.map((item) => item.code),
		removed: [...previousByCode.keys()].filter((code) => !seenCodes.has(code)),
		renumbered: [],
		renamed: [],
	}
	for (const item of outItems) {
		const before = previousByCode.get(item.code)
		if (!before) continue
		if (before.number !== item.number) {
			changes.renumbered.push({
				code: item.code,
				from: before.number,
				to: item.number,
			})
		}
		if (before.names.ja !== item.names.ja) {
			changes.renamed.push({
				code: item.code,
				from: before.names.ja,
				to: item.names.ja,
			})
		}
	}

	return { data: { schemaVersion: 1, dataset, items: outItems }, changes }
}

/** JSONファイルの中身。docs-siteのBiomeの整形（タブ・末尾改行）に合わせる。 */
export function serializeMenuData(data: SiteMenuData): string {
	return `${JSON.stringify(data, null, '\t')}\n`
}
