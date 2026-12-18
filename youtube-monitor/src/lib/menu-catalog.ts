/**
 * 注文メニューの一覧（menu.json）の読み取り。
 *
 * Bot（system/core/menucatalog）と同じ規則で、一覧を「全体を受け入れる」か「全体を捨てる」かのどちらかにする。
 * 番号と販売中／終了は一覧に書かれた値をそのまま使い、並び順から計算しない。
 * 受け入れ条件は system/core/menucatalog/testdata/menu-catalog-golden.json に事例として固定し、
 * Go と TypeScript の両方のテストが同じファイルを読む。規則を変えるときは両方の実装とこのファイルを一緒に変える。
 *
 * 取得先の URL はここでは扱わない（サーバー側の src/server/menu-catalog-source.ts だけが知る）。
 * 拒否の理由には品の名前や code を含めない（ログに載せても安全にするため）。
 */

export const MENU_CATALOG_SCHEMA_VERSION = 1
/** 受け入れる一覧の大きさの上限（1MiB）。これを超える本文は捨てる。 */
export const MENU_CATALOG_MAX_BODY_BYTES = 1 << 20

export type MenuCatalogItem = {
	number: number
	code: string
	/** 日本語名。配信画面はこれを表示する。 */
	name: string
	/** `https` の `.svg` の URL。 */
	image: string
	onSale: boolean
}

/** 受け入れた一覧。品は番号の昇順で、終了した品も含む。作成後は変更しない。 */
export type MenuCatalog = { readonly items: readonly MenuCatalogItem[] }

export type MenuCatalogParseResult =
	| { ok: true; catalog: MenuCatalog }
	| { ok: false; reason: string }

/** サーバーが配信画面へ返す形。名前は日本語だけを持つ。 */
export type MenuCatalogWire = {
	schemaVersion: typeof MENU_CATALOG_SCHEMA_VERSION
	items: {
		number: number
		code: string
		names: { ja: string }
		image: string
		onSale: boolean
	}[]
}

/**
 * JSON.parse で数を読むときの、書かれたままの文字列つきの値。
 * Go は `1.0` や `1e0` を整数の欄に入れると拒否するが、JavaScript は数として 1 にしてしまう。
 * 書かれたままの文字列を残して、整数の書き方かどうかをこちらで確かめる。
 */
class RawNumber {
	readonly value: number
	readonly source: string | undefined
	constructor(value: number, source: string | undefined) {
		this.value = value
		this.source = source
	}
}

const INTEGER_LITERAL = /^-?(?:0|[1-9][0-9]*)$/

/**
 * 整数の欄の値。整数の書き方でない・JavaScript で正確に表せない数は undefined。
 * 2^53 を超える整数は Go（int64）なら受け入れるが、ここでは捨てる（番号として現実には現れない）。
 */
const readInteger = (value: unknown): number | undefined => {
	if (value instanceof RawNumber) {
		if (value.source === undefined || !INTEGER_LITERAL.test(value.source)) {
			return undefined
		}
		return Number.isSafeInteger(value.value) ? value.value : undefined
	}
	return typeof value === 'number' && Number.isSafeInteger(value)
		? value
		: undefined
}

const isObject = (value: unknown): value is Record<string, unknown> =>
	typeof value === 'object' &&
	value !== null &&
	!Array.isArray(value) &&
	!(value instanceof RawNumber)

/**
 * 欄の値。名前が完全に一致する欄だけを読む。同じ欄が複数あれば、JSON.parse が後ろの値だけを残す。
 * Bot（Go）も欄ごとに分けてから読み、後ろの値だけを使う（構造体へ直接読むと前の値に重ねて読むため）。
 */
const field = (object: Record<string, unknown>, name: string): unknown =>
	Object.hasOwn(object, name) ? object[name] : undefined

/**
 * Go の strings.EqualFold（Unicode の単純な大文字小文字の対応）で、英字だけの名前 ascii と同じとみなされる文字列か。
 * 英字に対応する ASCII 以外の文字は、ſ（U+017F）と K（U+212A、ケルビン記号）だけである。
 */
const foldsToAscii = (key: string, ascii: string): boolean => {
	const chars = Array.from(key)
	if (chars.length !== ascii.length) {
		return false
	}
	return chars.every((char, index) => {
		const folded =
			char === '\u017f' ? 's' : char === '\u212a' ? 'k' : char.toLowerCase()
		return folded.length === 1 && folded === ascii[index].toLowerCase()
	})
}

/**
 * 読む欄と大文字・小文字だけが違う名前の欄があるか。
 * Go の encoding/json は欄の名前の大文字・小文字を区別せずに当てはめるため、そうした欄があると
 * Bot と配信画面で番号や販売状況が食い違いうる。Bot と同じく、一覧ごと捨てる。
 */
const hasCaseVariantKey = (
	object: Record<string, unknown>,
	names: readonly string[],
): boolean =>
	Object.keys(object).some((key) =>
		names.some((name) => key !== name && foldsToAscii(key, name)),
	)

const CATALOG_KEYS = ['schemaVersion', 'items'] as const
const ITEM_KEYS = ['number', 'code', 'names', 'image', 'onSale'] as const
const NAMES_KEYS = ['ja'] as const

/**
 * Go の unicode.IsSpace と同じ空白（JavaScript の trim とは U+0085 と U+FEFF が違う）。
 * 範囲は [開始, 終了]。
 */
const GO_SPACE_RANGES: readonly (readonly [number, number])[] = [
	[0x09, 0x0d],
	[0x20, 0x20],
	[0x85, 0x85],
	[0xa0, 0xa0],
	[0x1680, 0x1680],
	[0x2000, 0x200a],
	[0x2028, 0x2029],
	[0x202f, 0x202f],
	[0x205f, 0x205f],
	[0x3000, 0x3000],
]

const isBlank = (text: string): boolean => {
	for (const char of text) {
		const codePoint = char.codePointAt(0) ?? 0
		if (
			!GO_SPACE_RANGES.some(
				([from, to]) => codePoint >= from && codePoint <= to,
			)
		) {
			return false
		}
	}
	return true
}

/** URL に含まれると、WHATWG の URL と Go の url.Parse の読み方が分かれる文字（空白・制御文字・バックスラッシュ）。 */
const hasAmbiguousUrlChar = (raw: string): boolean => {
	for (let i = 0; i < raw.length; i++) {
		const code = raw.charCodeAt(i)
		if (code <= 0x20 || code === 0x7f || code === 0x5c) {
			return true
		}
	}
	return false
}

/**
 * `https://` の直後のホスト部分（ユーザー情報とポートを除く）が、Go の url.Parse でも空でなく、
 * WHATWG の URL が補ったり別の文字に読み替えたりしない書き方かどうか。
 */
const hasPlainHost = (raw: string): boolean => {
	const rest = raw.slice('https://'.length)
	const authority = rest.slice(0, rest.search(/[/?#]|$/))
	const hostAndPort = authority.slice(authority.lastIndexOf('@') + 1)
	// `https:///host/…` は WHATWG が余分な `/` を無視して host を読むが、Go はホストが空として拒否する。
	// ホストの `%` も WHATWG は戻して読むが、Go は拒否する。
	return (
		hostAndPort !== '' &&
		!hostAndPort.startsWith(':') &&
		!authority.includes('%')
	)
}

/**
 * 書かれたとおりのホストを指す `https` の URL なら、読んだ URL を返す。そうでなければ undefined。
 * WHATWG の URL は `https:/host` や `https:\\host` を補って受け入れるが、Go の url.Parse は拒否する。
 * 画像の URL にも、一覧の取得先の URL にも使い、書かれた場所と別の場所を指す読み方を避ける。
 */
export const parsePlainHttpsUrl = (raw: string): URL | undefined => {
	if (
		!/^https:\/\//i.test(raw) ||
		hasAmbiguousUrlChar(raw) ||
		!hasPlainHost(raw)
	) {
		return undefined
	}
	let url: URL
	try {
		url = new URL(raw)
	} catch {
		return undefined
	}
	return url.protocol === 'https:' && url.hostname !== '' ? url : undefined
}

/** `https` の URL で、パスが `.svg` で終わる。 */
const isHttpsSvg = (raw: string): boolean => {
	const url = parsePlainHttpsUrl(raw)
	if (!url) {
		return false
	}
	try {
		// Go の u.Path は、% 記号の表記を戻したあとのパス。
		return decodeURIComponent(url.pathname).endsWith('.svg')
	} catch {
		return false
	}
}

const invalid = (reason: string): MenuCatalogParseResult => ({
	ok: false,
	reason,
})

/** JSON として読んだ値を検査して一覧にする。1つでも条件を満たさなければ全体を捨てる。知らない項目は無視する。 */
const validateMenuCatalog = (root: unknown): MenuCatalogParseResult => {
	if (!isObject(root)) {
		return invalid('body is not a catalog object')
	}
	if (hasCaseVariantKey(root, CATALOG_KEYS)) {
		return invalid('catalog has a key that differs only in case')
	}
	if (
		readInteger(field(root, 'schemaVersion')) !== MENU_CATALOG_SCHEMA_VERSION
	) {
		return invalid(`schemaVersion must be ${MENU_CATALOG_SCHEMA_VERSION}`)
	}
	const rawItems = field(root, 'items')
	// 終了した品も一覧に残すため、items が空なのは品が消えている（壊れている）状態である。
	if (!Array.isArray(rawItems) || rawItems.length === 0) {
		return invalid('items is empty')
	}

	const items: MenuCatalogItem[] = []
	const numbers = new Set<number>()
	const codes = new Set<string>()
	for (const [index, rawItem] of rawItems.entries()) {
		if (!isObject(rawItem)) {
			return invalid(`items[${index}] is not an object`)
		}
		if (hasCaseVariantKey(rawItem, ITEM_KEYS)) {
			return invalid(`items[${index}] has a key that differs only in case`)
		}
		const number = readInteger(field(rawItem, 'number'))
		if (number === undefined || number < 1) {
			return invalid(`items[${index}].number must be 1 or more`)
		}
		if (numbers.has(number)) {
			return invalid(`items[${index}].number is duplicated`)
		}
		const code = field(rawItem, 'code')
		if (typeof code !== 'string' || isBlank(code)) {
			return invalid(`items[${index}].code is empty`)
		}
		if (codes.has(code)) {
			return invalid(`items[${index}].code is duplicated`)
		}
		const names = field(rawItem, 'names')
		if (isObject(names) && hasCaseVariantKey(names, NAMES_KEYS)) {
			return invalid(
				`items[${index}].names has a key that differs only in case`,
			)
		}
		const name = isObject(names) ? field(names, 'ja') : undefined
		if (typeof name !== 'string' || isBlank(name)) {
			return invalid(`items[${index}].names.ja is empty`)
		}
		const image = field(rawItem, 'image')
		if (typeof image !== 'string' || !isHttpsSvg(image)) {
			return invalid(`items[${index}].image must be an https .svg URL`)
		}
		const onSale = field(rawItem, 'onSale')
		if (typeof onSale !== 'boolean') {
			return invalid(`items[${index}].onSale is missing`)
		}
		numbers.add(number)
		codes.add(code)
		items.push({ number, code, name, image, onSale })
	}
	items.sort((a, b) => a.number - b.number)
	return { ok: true, catalog: { items } }
}

const decoder = new TextDecoder('utf-8', { fatal: false, ignoreBOM: true })
const encoder = new TextEncoder()

/**
 * 取得した本文を検査して一覧にする。
 * 文字列で渡された本文は UTF-8 のバイト数で大きさを数える。
 */
export const parseMenuCatalog = (
	body: string | Uint8Array,
): MenuCatalogParseResult => {
	const bytes = typeof body === 'string' ? encoder.encode(body) : body
	if (bytes.byteLength > MENU_CATALOG_MAX_BODY_BYTES) {
		return invalid(`body is larger than ${MENU_CATALOG_MAX_BODY_BYTES} bytes`)
	}
	let root: unknown
	try {
		// 先頭の BOM は文字として残し、Go と同じく JSON として読めない本文にする。
		root = JSON.parse(
			decoder.decode(bytes),
			(_key, value, context?: { source?: string }) =>
				typeof value === 'number'
					? new RawNumber(value, context?.source)
					: value,
		)
	} catch {
		// 例外のメッセージには本文の一部が入りうるため、理由には使わない。
		return invalid('body is not a valid catalog JSON')
	}
	return validateMenuCatalog(root)
}

/** サーバーから届いた、すでに JSON として読んだ値を検査して一覧にする。 */
export const parseMenuCatalogWire = (value: unknown): MenuCatalogParseResult =>
	validateMenuCatalog(value)

/** 2つの一覧の内容が同じか。同じなら、読み直しても画面の再計算をしないために参照を保つ。 */
export const isSameMenuCatalog = (a: MenuCatalog, b: MenuCatalog): boolean =>
	a.items.length === b.items.length &&
	a.items.every((item, index) => {
		const other = b.items[index]
		return (
			item.number === other.number &&
			item.code === other.code &&
			item.name === other.name &&
			item.image === other.image &&
			item.onSale === other.onSale
		)
	})

export const menuCatalogToWire = (catalog: MenuCatalog): MenuCatalogWire => ({
	schemaVersion: MENU_CATALOG_SCHEMA_VERSION,
	items: catalog.items.map((item) => ({
		number: item.number,
		code: item.code,
		names: { ja: item.name },
		image: item.image,
		onSale: item.onSale,
	})),
})
