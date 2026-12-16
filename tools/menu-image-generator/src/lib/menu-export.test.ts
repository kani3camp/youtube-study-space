import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import * as fs from 'node:fs'
import * as os from 'node:os'
import * as path from 'node:path'
import { describe, it } from 'node:test'
import type { SiteMenuData } from '../types'
import {
	buildMenuData,
	imageFileName,
	type SourceMenuItem,
	serializeMenuData,
} from './menu-export'
import { assertValidImage, detectExtension } from './menu-images'
import { SAMPLE_DIR, SAMPLE_MENU } from './sample-menu'
import {
	readExistingMenuData,
	SITE_DATA_FILE,
	SITE_IMAGE_FILES_DIR,
	writeSiteFiles,
} from './site-files'

const src = (code: string, name: string): SourceMenuItem => ({
	code,
	name,
	imageFile: imageFileName(code, 'svg'),
})

describe('buildMenuData', () => {
	it('番号は code の昇順で 1 から振り、データに明記する（入力の順序に依らない）', () => {
		const { data } = buildMenuData(
			'sample',
			[src('sample-c', 'C'), src('sample-a', 'A'), src('sample-b', 'B')],
			null,
		)
		assert.deepEqual(
			data.items.map((i) => [i.number, i.code]),
			[
				[1, 'sample-a'],
				[2, 'sample-b'],
				[3, 'sample-c'],
			],
		)
	})

	it('手で足した外国語の名前を、書き出し直しても引き継ぐ', () => {
		const previous: SiteMenuData = {
			schemaVersion: 1,
			dataset: 'sample',
			items: [
				{
					number: 1,
					code: 'sample-a',
					names: { ja: 'あ', en: 'A', ko: '아', 'zh-Hant': '啊' },
					image: 'img/menu/sample-a.svg',
				},
			],
		}
		const { data } = buildMenuData(
			'sample',
			[src('sample-a', 'あ'), src('sample-b', 'い')],
			previous,
		)
		assert.deepEqual(data.items[0].names, {
			ja: 'あ',
			en: 'A',
			ko: '아',
			'zh-Hant': '啊',
		})
		assert.deepEqual(data.items[1].names, { ja: 'い' })
	})

	it('日本語の名前は入力（Firestore）を正本にし、変わった品を報告する', () => {
		const previous: SiteMenuData = {
			schemaVersion: 1,
			dataset: 'sample',
			items: [
				{
					number: 1,
					code: 'sample-a',
					names: { ja: '古い名前', en: 'Old' },
					image: 'img/menu/sample-a.svg',
				},
			],
		}
		const { data, changes } = buildMenuData(
			'sample',
			[src('sample-a', '新しい名前')],
			previous,
		)
		assert.equal(data.items[0].names.ja, '新しい名前')
		assert.equal(data.items[0].names.en, 'Old')
		assert.deepEqual(changes.renamed, [
			{ code: 'sample-a', from: '古い名前', to: '新しい名前' },
		])
	})

	it('途中に品が入って番号がずれたら、ずれた品を報告する。なくなった品の名前は残さない', () => {
		const previous: SiteMenuData = {
			schemaVersion: 1,
			dataset: 'sample',
			items: [
				{
					number: 1,
					code: 'sample-b',
					names: { ja: 'B' },
					image: 'img/menu/sample-b.svg',
				},
				{
					number: 2,
					code: 'sample-z',
					names: { ja: 'Z', en: 'Z' },
					image: 'img/menu/sample-z.svg',
				},
			],
		}
		const { data, changes } = buildMenuData(
			'sample',
			[src('sample-a', 'A'), src('sample-b', 'B')],
			previous,
		)
		assert.deepEqual(changes.added, ['sample-a'])
		assert.deepEqual(changes.removed, ['sample-z'])
		assert.deepEqual(changes.renumbered, [{ code: 'sample-b', from: 1, to: 2 }])
		assert.equal(data.items.length, 2)
	})

	it('同じ入力から何度書き出しても同じ内容になる', () => {
		const items = [src('sample-b', 'B'), src('sample-a', 'A')]
		const first = buildMenuData('sample', items, null).data
		const second = buildMenuData('sample', items, first).data
		assert.equal(serializeMenuData(second), serializeMenuData(first))
	})

	it('code の重複と、絵のファイル名の衝突を止める', () => {
		assert.throws(
			() =>
				buildMenuData(
					'sample',
					[src('sample-a', 'A'), src('sample-a', 'B')],
					null,
				),
			/重複/,
		)
		assert.throws(
			() =>
				buildMenuData(
					'sample',
					[src('sample a', 'A'), src('sample_a', 'B')],
					null,
				),
			/絵のファイル名が重なります/,
		)
	})
})

describe('imageFileName', () => {
	it('ファイル名に使えない文字は _ にする', () => {
		assert.equal(imageFileName('a/b c', 'svg'), 'a_b_c.svg')
	})
})

describe('絵の取り込み', () => {
	const bytes = (text: string) => new TextEncoder().encode(text)
	it('SVG は通し、スクリプトを含むものは止める', () => {
		assertValidImage(
			'svg',
			bytes('<svg xmlns="http://www.w3.org/2000/svg"></svg>'),
			'x',
		)
		assert.throws(
			() =>
				assertValidImage(
					'svg',
					bytes('<svg><script>alert(1)</script></svg>'),
					'x',
				),
			/危険/,
		)
		assert.throws(
			() => assertValidImage('svg', bytes('<svg onload="x()"></svg>'), 'x'),
			/危険/,
		)
		assert.throws(
			() => assertValidImage('svg', bytes('<html></html>'), 'x'),
			/SVGとして/,
		)
	})
	it('XML宣言やコメントが先頭にあるSVGも通し、コメントだらけの入力でも固まらない', () => {
		assertValidImage(
			'svg',
			bytes('<?xml version="1.0"?>\n<!-- c --><svg></svg>'),
			'x',
		)
		const started = Date.now()
		assert.throws(
			() => assertValidImage('svg', bytes('<!---->'.repeat(50000)), 'x'),
			/SVGとして/,
		)
		assert.ok(Date.now() - started < 2000)
	})
	it('空のファイルと大きすぎるファイルを止める', () => {
		assert.throws(() => assertValidImage('png', new Uint8Array(0), 'x'), /空/)
		assert.throws(
			() => assertValidImage('png', new Uint8Array(2 * 1024 * 1024), 'x'),
			/大きすぎ/,
		)
	})
	it('種類は Content-Type を優先し、なければ URL の拡張子で決める', () => {
		assert.equal(detectExtension('image/svg+xml; charset=utf-8', '/a'), 'svg')
		assert.equal(detectExtension('application/octet-stream', '/a/b.png'), 'png')
		assert.equal(detectExtension(null, '/a/b.JPEG'), 'jpg')
		assert.equal(detectExtension('text/html', '/a/b'), null)
	})
})

describe('見本の書き出し（Firestore なし）', () => {
	const sampleItems = (): SourceMenuItem[] =>
		SAMPLE_MENU.map((s) => ({ code: s.code, name: s.name, imageFile: s.file }))
	const assets = (): Map<string, Uint8Array> =>
		new Map(
			SAMPLE_MENU.map((s) => [
				s.file,
				new Uint8Array(fs.readFileSync(path.join(SAMPLE_DIR, s.file))),
			]),
		)

	it('docs-site の検査を通るファイルを書き、再実行しても手で足した名前が残る', () => {
		const siteDir = fs.mkdtempSync(path.join(os.tmpdir(), 'menu-site-test-'))
		try {
			const first = buildMenuData('sample', sampleItems(), null).data
			writeSiteFiles(siteDir, first, assets())

			// 手で外国語の名前を足す
			const file = path.join(siteDir, SITE_DATA_FILE)
			const edited = JSON.parse(fs.readFileSync(file, 'utf8')) as SiteMenuData
			edited.items[0].names.en = 'Hand-written'
			fs.writeFileSync(file, serializeMenuData(edited))

			const previous = readExistingMenuData(siteDir)
			const again = buildMenuData('sample', sampleItems(), previous).data
			writeSiteFiles(siteDir, again, assets())

			const result = JSON.parse(fs.readFileSync(file, 'utf8')) as SiteMenuData
			assert.equal(result.items[0].names.en, 'Hand-written')
			assert.equal(result.items.length, SAMPLE_MENU.length)
		} finally {
			fs.rmSync(siteDir, { recursive: true, force: true })
		}
	})

	it('今回使わない前回の絵は消すが、絵ではないファイルは残す', () => {
		const siteDir = fs.mkdtempSync(path.join(os.tmpdir(), 'menu-site-test-'))
		try {
			const imageDir = path.join(siteDir, SITE_IMAGE_FILES_DIR)
			fs.mkdirSync(imageDir, { recursive: true })
			fs.writeFileSync(path.join(imageDir, 'old.svg'), '<svg/>')
			fs.writeFileSync(path.join(imageDir, 'biome.json'), '{}')
			writeSiteFiles(
				siteDir,
				buildMenuData('sample', sampleItems(), null).data,
				assets(),
			)
			assert.equal(fs.existsSync(path.join(imageDir, 'old.svg')), false)
			assert.equal(fs.existsSync(path.join(imageDir, 'biome.json')), true)
		} finally {
			fs.rmSync(siteDir, { recursive: true, force: true })
		}
	})

	it('検査に通らないデータは、サイトのファイルを書き換える前に止める', () => {
		const siteDir = fs.mkdtempSync(path.join(os.tmpdir(), 'menu-site-test-'))
		try {
			const data = buildMenuData('sample', sampleItems(), null).data
			data.items[1].number = 1 // 番号の重複
			assert.throws(() => writeSiteFiles(siteDir, data, assets()), /検査に失敗/)
			assert.equal(fs.existsSync(path.join(siteDir, SITE_DATA_FILE)), false)
		} finally {
			fs.rmSync(siteDir, { recursive: true, force: true })
		}
	})

	it('番号が抜けていても、品が0件でも、検査を通して書き出せる', () => {
		const siteDir = fs.mkdtempSync(path.join(os.tmpdir(), 'menu-site-test-'))
		try {
			const gap = buildMenuData('sample', sampleItems(), null).data
			gap.items[2].number = 201
			gap.items[3].number = 202
			gap.items[4].number = 203
			writeSiteFiles(siteDir, gap, assets())
			const empty: SiteMenuData = {
				schemaVersion: 1,
				dataset: 'real',
				items: [],
			}
			writeSiteFiles(siteDir, empty, new Map())
			assert.deepEqual(readExistingMenuData(siteDir)?.items, [])
			assert.deepEqual(
				fs.readdirSync(path.join(siteDir, SITE_IMAGE_FILES_DIR)),
				[],
			)
		} finally {
			fs.rmSync(siteDir, { recursive: true, force: true })
		}
	})

	it('見本のデータは公開用の検査（--release）で落ちる', () => {
		const siteDir = fs.mkdtempSync(path.join(os.tmpdir(), 'menu-site-test-'))
		try {
			writeSiteFiles(
				siteDir,
				buildMenuData('sample', sampleItems(), null).data,
				assets(),
			)
			const checker = path.resolve(
				__dirname,
				'../../../../docs-site/scripts/check-menu-data.ts',
			)
			assert.throws(
				() =>
					execFileSync(
						process.execPath,
						['--no-warnings', checker, '--site-dir', siteDir, '--release'],
						{
							stdio: 'pipe',
						},
					),
				/./,
			)
		} finally {
			fs.rmSync(siteDir, { recursive: true, force: true })
		}
	})
})
