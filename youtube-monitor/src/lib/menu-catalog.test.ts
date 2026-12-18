import { readFileSync } from 'node:fs'
import path from 'node:path'
import {
	MENU_CATALOG_MAX_BODY_BYTES,
	type MenuCatalog,
	menuCatalogToWire,
	parseMenuCatalog,
	parseMenuCatalogWire,
} from './menu-catalog'

type GoldenLookup = {
	number: number
	want: 'onSale' | 'ended' | 'notFound'
	code?: string
	name?: string
}

type GoldenCase = {
	name: string
	/** 文字列ならそのまま本文、それ以外は JSON として直列化した本文。 */
	body: unknown
	accepted: boolean
	onSaleCount?: number
	lookups?: GoldenLookup[]
}

// Bot（Go）のテストと同じファイル。受け入れと拒否の判定をそろえる。
const goldenCases: GoldenCase[] = JSON.parse(
	readFileSync(
		path.resolve(
			import.meta.dirname,
			'../../../system/core/menucatalog/testdata/menu-catalog-golden.json',
		),
		'utf8',
	),
)

const bodyText = (tc: GoldenCase): string =>
	typeof tc.body === 'string' ? tc.body : JSON.stringify(tc.body)

const lookupState = (catalog: MenuCatalog, number: number) => {
	const item = catalog.items.find((candidate) => candidate.number === number)
	if (!item) {
		return { state: 'notFound' as const, item }
	}
	return { state: item.onSale ? ('onSale' as const) : ('ended' as const), item }
}

const sampleItem = (overrides: Record<string, unknown> = {}) => ({
	number: 1,
	code: 'sample-tea',
	names: { ja: '見本の紅茶' },
	image: 'https://example.com/menu/images/sample-tea.svg',
	onSale: true,
	...overrides,
})
const bodyOf = (items: unknown[], extra: Record<string, unknown> = {}) =>
	JSON.stringify({ schemaVersion: 1, items, ...extra })

describe('menu catalog: shared golden cases with the bot', () => {
	test('the golden file has cases for both accepted and rejected bodies', () => {
		expect(goldenCases.some((tc) => tc.accepted)).toBe(true)
		expect(goldenCases.filter((tc) => !tc.accepted).length).toBeGreaterThan(10)
	})

	test.each(goldenCases.map((tc) => [tc.name, tc] as const))(
		'%s',
		(_name, tc) => {
			const result = parseMenuCatalog(bodyText(tc))
			expect(result.ok).toBe(tc.accepted)
			if (!result.ok) {
				return
			}
			expect(result.catalog.items.filter((item) => item.onSale)).toHaveLength(
				tc.onSaleCount ?? 0,
			)
			for (const want of tc.lookups ?? []) {
				const { state, item } = lookupState(result.catalog, want.number)
				expect(state, `number=${want.number}`).toBe(want.want)
				if (want.want !== 'notFound') {
					expect(item?.code).toBe(want.code)
					expect(item?.name).toBe(want.name)
				}
			}
		},
	)
})

describe('menu catalog: reading rules', () => {
	test('uses the written number and onSale value, and orders items by number', () => {
		const result = parseMenuCatalog(
			bodyOf([
				sampleItem({ number: 116, code: 'c', names: { ja: '三桁' } }),
				sampleItem({ number: 7, code: 'a', onSale: false }),
				sampleItem({ number: 40, code: 'b' }),
			]),
		)
		expect(
			result.ok && result.catalog.items.map((i) => [i.number, i.onSale]),
		).toEqual([
			[7, false],
			[40, true],
			[116, true],
		])
	})

	test('accepts a body of exactly 1 MiB and rejects one byte more', () => {
		const base = new TextEncoder().encode(bodyOf([sampleItem()]))
		const padded = (size: number) => {
			const bytes = new Uint8Array(size).fill(0x20)
			bytes.set(base)
			return bytes
		}
		expect(parseMenuCatalog(padded(MENU_CATALOG_MAX_BODY_BYTES)).ok).toBe(true)
		expect(parseMenuCatalog(padded(MENU_CATALOG_MAX_BODY_BYTES + 1)).ok).toBe(
			false,
		)
	})

	test('counts the size of a string body in UTF-8 bytes, not characters', () => {
		const ascii = bodyOf([sampleItem({ names: { ja: 'a' } })])
		const wide = bodyOf([sampleItem({ names: { ja: 'あ' } })]) // 3 bytes for 1 character
		const room = MENU_CATALOG_MAX_BODY_BYTES - ascii.length
		expect(parseMenuCatalog(ascii + ' '.repeat(room)).ok).toBe(true)
		// 文字数は上限以下でも、バイト数が上限を超える。
		expect(wide.length + room).toBeLessThanOrEqual(MENU_CATALOG_MAX_BODY_BYTES)
		expect(parseMenuCatalog(wide + ' '.repeat(room)).ok).toBe(false)
	})

	test('does not echo the content of the body in the rejection reason', () => {
		const result = parseMenuCatalog(
			bodyOf([
				sampleItem({
					code: 'secret-code',
					names: { ja: '秘密の名前' },
					image: 'http://example.com/secret.svg',
				}),
			]),
		)
		expect(result.ok).toBe(false)
		if (!result.ok) {
			expect(result.reason).not.toContain('secret')
			expect(result.reason).not.toContain('秘密')
		}
		const broken = parseMenuCatalog('{"schemaVersion": 1, "secret-key": ')
		expect(broken.ok === false && broken.reason).not.toContain('secret')
	})

	test('ignores unknown fields, including non-integer numbers in them', () => {
		expect(
			parseMenuCatalog(
				bodyOf([sampleItem({ price: 1.5, tags: [1e3] })], {
					generatedAt: 1.25,
				}),
			).ok,
		).toBe(true)
	})
})

// Go の encoding/json は、整数の欄に `1.0` や `1e0` と書かれた数を拒否する。JSON.parse は 1 と読むため、書かれたままで確かめる。
describe('menu catalog: numbers must be written as integers like the bot requires', () => {
	const withNumberLiteral = (literal: string) =>
		`{"schemaVersion":1,"items":[{"number":${literal},"code":"sample-tea","names":{"ja":"見本の紅茶"},"image":"https://example.com/a.svg","onSale":true}]}`

	test.each([
		'1.0',
		'1e0',
		'1E0',
		'10e-1',
		'1.5',
		'0',
		'-1',
		'-0',
		'1e400',
		'"1"',
		'null',
		'true',
	])('rejects number %s', (literal) => {
		expect(parseMenuCatalog(withNumberLiteral(literal)).ok).toBe(false)
	})

	test.each(['1', '42', '116', '9007199254740991'])(
		'accepts number %s',
		(literal) => {
			const result = parseMenuCatalog(withNumberLiteral(literal))
			expect(result.ok && result.catalog.items[0].number).toBe(Number(literal))
		},
	)

	test('rejects an integer that JavaScript cannot represent exactly', () => {
		expect(parseMenuCatalog(withNumberLiteral('9007199254740993')).ok).toBe(
			false,
		)
	})

	test.each(['1.0', '1e0', '2'])('rejects schemaVersion %s', (literal) => {
		const body = `{"schemaVersion":${literal},"items":[{"number":1,"code":"a","names":{"ja":"あ"},"image":"https://example.com/a.svg","onSale":true}]}`
		expect(parseMenuCatalog(body).ok).toBe(false)
	})
})

// 欄は名前が完全に一致するものだけを読む。大文字・小文字だけが違う名前の欄があれば、Bot と同じく一覧ごと捨てる
// （Go の encoding/json は大文字・小文字を区別せずに当てはめるため、読み方が食い違わないようにする）。
// 同じ名前の欄が複数あれば、JSON.parse は後ろの値だけを使う。Bot も欄ごとに分けてから読み、後ろの値だけを使う
// （共通のテスト用 JSON の「同じ欄が2回あれば」の例で固定している）。
describe('menu catalog: field matching follows the bot', () => {
	test('rejects field names that differ from the read fields only in case', () => {
		const body =
			'{"SchemaVersion":1,"ITEMS":[{"Number":1,"CODE":"a","Names":{"JA":"あ"},"Image":"https://example.com/a.svg","ONSALE":true}]}'
		expect(parseMenuCatalog(body).ok).toBe(false)
	})

	test('ignores unknown fields whose names do not fold to a read field', () => {
		const result = parseMenuCatalog(
			'{"schemaVersion":1,"items":[{"number":1,"code":"a","names":{"ja":"あ","JAPANESE":"x"},"image":"https://example.com/a.svg","onSale":true,"ıtems":1,"onSales":false}]}',
		)
		expect(result.ok && result.catalog.items[0].onSale).toBe(true)
	})

	test('does not treat a number as an object', () => {
		expect(
			parseMenuCatalog(
				'{"schemaVersion":1,"items":[{"number":1,"code":"a","names":5,"image":"https://example.com/a.svg","onSale":true}]}',
			).ok,
		).toBe(false)
	})

	test('uses the last of repeated fields', () => {
		const rejected = parseMenuCatalog(
			'{"schemaVersion":1,"items":[{"number":1,"number":0,"code":"a","names":{"ja":"あ"},"image":"https://example.com/a.svg","onSale":true}]}',
		)
		expect(rejected.ok).toBe(false)
		const accepted = parseMenuCatalog(
			'{"schemaVersion":1,"items":[{"number":0,"number":3,"code":"a","names":{"ja":"あ"},"image":"https://example.com/a.svg","onSale":true}]}',
		)
		expect(accepted.ok && accepted.catalog.items[0].number).toBe(3)
	})
})

describe('menu catalog: blank names and codes follow the bot', () => {
	test.each([
		['NEL (U+0085)', '\u0085'],
		['no-break space', ' '],
		['ideographic space', '　'],
		['line separator', ' '],
	])('treats %s as blank like Go unicode.IsSpace', (_label, space) => {
		expect(
			parseMenuCatalog(bodyOf([sampleItem({ names: { ja: space } })])).ok,
		).toBe(false)
		expect(
			parseMenuCatalog(bodyOf([sampleItem({ code: ` ${space}` })])).ok,
		).toBe(false)
	})

	test('does not treat a zero width no-break space (BOM) as blank, which Go does not either', () => {
		expect(
			parseMenuCatalog(bodyOf([sampleItem({ names: { ja: '﻿' } })])).ok,
		).toBe(true)
	})

	test('rejects a body that starts with a byte order mark', () => {
		expect(parseMenuCatalog(`﻿${bodyOf([sampleItem()])}`).ok).toBe(false)
		expect(
			parseMenuCatalog(
				new Uint8Array([
					0xef,
					0xbb,
					0xbf,
					...new TextEncoder().encode(bodyOf([sampleItem()])),
				]),
			).ok,
		).toBe(false)
	})
})

describe('menu catalog: image URLs follow the bot', () => {
	const imageAccepted = (image: unknown) =>
		parseMenuCatalog(bodyOf([sampleItem({ image })])).ok

	test.each([
		'https://example.com/a.svg',
		'HTTPS://example.com/a.svg',
		'https://example.com:8443/a/b.svg?v=2#top',
		'https://user@example.com/a.svg',
		'https://example.com/a%2Esvg',
		'https://example.com/.svg',
	])('accepts %s', (image) => {
		expect(imageAccepted(image)).toBe(true)
	})

	test.each([
		'http://example.com/a.svg',
		'//example.com/a.svg',
		'/images/a.svg',
		'https:/example.com/a.svg',
		'https:example.com/a.svg',
		'https:\\\\example.com\\a.svg',
		'https://example.com\\a.svg',
		'https://example.com/a.SVG',
		'https://example.com/a.png',
		'https://example.com/a.svg/',
		'https://example.com/a.svg%zz',
		'https://example.com/a b.svg',
		'https://example.com:abc/a.svg',
		'https:///a.svg',
		'https:///example.com/a.svg',
		'https://ex%61mple.com/a.svg',
		'https://:443/a.svg',
		'https://',
		'ftp://example.com/a.svg',
		'javascript:alert(1)//.svg',
		'data:image/svg+xml,<svg/>',
		'',
		' https://example.com/a.svg',
		'https://example.com/a.svg ',
		42,
		null,
	])('rejects %j', (image) => {
		expect(imageAccepted(image)).toBe(false)
	})
})

describe('menu catalog: wire format between the server and the screen', () => {
	test('round trips an accepted catalog and keeps only what the screen needs', () => {
		const parsed = parseMenuCatalog(
			bodyOf([
				sampleItem({
					number: 2,
					code: 'b',
					names: { ja: 'い', en: 'B' },
					extra: 1,
				}),
				sampleItem({ number: 1, code: 'a', onSale: false }),
			]),
		)
		if (!parsed.ok) {
			throw new Error('unexpected rejection')
		}
		const wire = menuCatalogToWire(parsed.catalog)
		expect(wire.items.map((item) => item.number)).toEqual([1, 2])
		expect(Object.keys(wire.items[1])).toEqual([
			'number',
			'code',
			'names',
			'image',
			'onSale',
		])
		expect(wire.items[1].names).toEqual({ ja: 'い' })
		const again = parseMenuCatalogWire(JSON.parse(JSON.stringify(wire)))
		expect(again.ok && again.catalog).toEqual(parsed.catalog)
	})

	test.each([null, [], 'text', 1, {}, { schemaVersion: 1, items: [] }])(
		'rejects a wire value that is not a catalog: %j',
		(value) => {
			expect(parseMenuCatalogWire(value).ok).toBe(false)
		},
	)
})
