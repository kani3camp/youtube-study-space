import * as fs from 'node:fs'
import * as path from 'node:path'
import * as puppeteer from 'puppeteer'
import { renderMenuBoardToHtml } from './components/MenuBoard'
import { fetchMenuItems, splitIntoPages } from './lib/firestore'
import {
	buildMenuData,
	imageFileName,
	type MenuChanges,
	type SourceMenuItem,
} from './lib/menu-export'
import {
	downloadImage,
	type ImageAsset,
	readImageFile,
	toDataUri,
} from './lib/menu-images'
import { SAMPLE_DIR, SAMPLE_MENU } from './lib/sample-menu'
import {
	DEFAULT_SITE_DIR,
	readExistingMenuData,
	writeSiteFiles,
} from './lib/site-files'
import type { MenuItemWithNumber, SiteMenuData } from './types'

// 定数
const IMAGE_SIZE = 2048
const JPEG_QUALITY = 95
const ITEMS_PER_PAGE = 12
const IMAGE_LOAD_TIMEOUT = 30000 // 30秒
const OUTPUT_DIR = path.resolve(__dirname, '../output')

/**
 * 画像の読み込み完了を待つ
 */
async function waitForImages(page: puppeteer.Page): Promise<void> {
	await page.evaluate(() => {
		return new Promise<void>((resolve, reject) => {
			const images = Array.from(document.querySelectorAll('img'))

			if (images.length === 0) {
				resolve()
				return
			}

			let loadedCount = 0
			const totalCount = images.length

			const checkComplete = () => {
				loadedCount++
				if (loadedCount === totalCount) {
					resolve()
				}
			}

			for (const img of images) {
				if (img.complete) {
					checkComplete()
				} else {
					img.onload = checkComplete
					img.onerror = () => {
						reject(new Error(`画像の読み込みに失敗しました: ${img.src}`))
					}
				}
			}
		})
	})
}

/**
 * HTMLからJPEG画像を生成する
 */
async function generateImage(
	html: string,
	outputPath: string,
	browser: puppeteer.Browser,
): Promise<void> {
	const page = await browser.newPage()

	try {
		// ビューポートを設定
		await page.setViewport({
			width: IMAGE_SIZE,
			height: IMAGE_SIZE,
			deviceScaleFactor: 1,
		})

		// HTMLをセット
		console.log('  - ページを読み込み中...')
		await page.setContent(html, {
			waitUntil: 'load',
			timeout: IMAGE_LOAD_TIMEOUT,
		})

		// 全画像の読み込み完了を待つ
		console.log('  - 画像リソースを読み込み中...')
		await Promise.race([
			waitForImages(page),
			new Promise<void>((_, reject) =>
				setTimeout(
					() => reject(new Error('画像読み込みタイムアウト')),
					IMAGE_LOAD_TIMEOUT,
				),
			),
		])

		// スクリーンショットを撮影
		console.log('  - スクリーンショットを撮影中...')
		await page.screenshot({
			path: outputPath,
			type: 'jpeg',
			quality: JPEG_QUALITY,
			clip: {
				x: 0,
				y: 0,
				width: IMAGE_SIZE,
				height: IMAGE_SIZE,
			},
		})

		console.log(`  - 保存完了: ${path.basename(outputPath)}`)
	} finally {
		await page.close()
	}
}

type Options = {
	/** Firestoreにつながず、見本の品で試す */
	sample: boolean
	/** メニュー表画像（お知らせ用）を作らず、ページ用のデータだけを書き出す */
	dataOnly: boolean
	/** ページ用のデータと絵の書き出し先（docs-siteのルート） */
	siteDir: string
}

function parseArgs(argv: string[]): Options {
	const options: Options = {
		sample: false,
		dataOnly: false,
		siteDir: DEFAULT_SITE_DIR,
	}
	for (let i = 0; i < argv.length; i++) {
		const arg = argv[i]
		if (arg === '--sample') {
			options.sample = true
		} else if (arg === '--data-only') {
			options.dataOnly = true
		} else if (arg === '--site-dir') {
			const value = argv[++i]
			if (!value)
				throw new Error('--site-dir にはディレクトリを指定してください')
			options.siteDir = path.resolve(value)
		} else {
			throw new Error(`不明な引数です: ${arg}`)
		}
	}
	return options
}

type Collected = {
	items: SourceMenuItem[]
	/** 絵のファイル名 → 中身 */
	assets: Map<string, ImageAsset>
}

/** 見本の品と絵を集める（ネットワーク不要） */
function collectSample(): Collected {
	const items: SourceMenuItem[] = []
	const assets = new Map<string, ImageAsset>()
	for (const sample of SAMPLE_MENU) {
		const asset = readImageFile(path.join(SAMPLE_DIR, sample.file), sample.code)
		const imageFile = imageFileName(sample.code, asset.extension)
		items.push({ code: sample.code, name: sample.name, imageFile })
		assets.set(imageFile, asset)
	}
	return { items, assets }
}

/** Firestoreから品を取得し、絵を取り込む */
async function collectFromFirestore(): Promise<Collected> {
	console.log('Firestoreからメニューアイテムを取得中...')
	const menuItems = await fetchMenuItems()

	const items: SourceMenuItem[] = []
	const assets = new Map<string, ImageAsset>()
	for (const menu of menuItems) {
		console.log(`  - 絵を取り込み中: ${menu.code}`)
		const asset = await downloadImage(menu.image, menu.code)
		const imageFile = imageFileName(menu.code, asset.extension)
		items.push({ code: menu.code, name: menu.name, imageFile })
		assets.set(imageFile, asset)
	}
	return { items, assets }
}

function reportChanges(changes: MenuChanges): void {
	const lines: string[] = []
	if (changes.added.length > 0) {
		lines.push(
			`追加された品: ${changes.added.join(', ')}（外国語の名前は手で足してください）`,
		)
	}
	if (changes.removed.length > 0) {
		lines.push(`なくなった品: ${changes.removed.join(', ')}`)
	}
	for (const change of changes.renumbered) {
		lines.push(
			`番号が変わった品: ${change.code} (${change.from} → ${change.to})`,
		)
	}
	for (const change of changes.renamed) {
		lines.push(
			`日本語名が変わった品: ${change.code} (${change.from} → ${change.to})。外国語の名前も見直してください`,
		)
	}
	if (lines.length === 0) {
		console.log('前回のデータからの変更はありません')
		return
	}
	console.log('前回のデータからの変更:')
	for (const line of lines) console.log(`  - ${line}`)
}

/** ページ用のデータと絵を書き出し、メニュー表画像の元になる品の一覧を返す */
async function exportSite(options: Options): Promise<MenuItemWithNumber[]> {
	const previous = readExistingMenuData(options.siteDir)
	if (options.sample && previous?.dataset === 'real') {
		throw new Error(
			`${options.siteDir} には本物のデータが入っています。見本で上書きしないよう中止しました`,
		)
	}

	const collected = options.sample
		? collectSample()
		: await collectFromFirestore()
	const { data, changes } = buildMenuData(
		options.sample ? 'sample' : 'real',
		collected.items,
		previous,
	)

	const assetBytes = new Map<string, Uint8Array>(
		[...collected.assets].map(([fileName, asset]) => [fileName, asset.bytes]),
	)
	writeSiteFiles(options.siteDir, data, assetBytes)
	console.log(`ページ用のデータを書き出しました: ${data.items.length}品`)
	reportChanges(changes)

	return boardItems(data, collected.assets)
}

/** メニュー表画像用に、絵をdata URIにして日本語名・番号と組み合わせる */
function boardItems(
	data: SiteMenuData,
	assets: Map<string, ImageAsset>,
): MenuItemWithNumber[] {
	return data.items.map((item) => {
		const asset = assets.get(path.basename(item.image))
		if (!asset) {
			throw new Error(`${item.code}: 絵が見つかりません (${item.image})`)
		}
		return {
			code: item.code,
			name: item.names.ja,
			number: item.number,
			image: toDataUri(asset.extension, asset.bytes),
		}
	})
}

/**
 * メイン処理
 */
async function main(): Promise<void> {
	console.log('=== Menu Image Generator ===\n')
	const options = parseArgs(process.argv.slice(2))

	// ページ用のデータと絵を書き出す（番号と名前の元データはFirestore）
	const menuItems = await exportSite(options)
	if (options.dataOnly) {
		console.log('\n=== 完了 ===')
		return
	}

	// 出力ディレクトリの作成
	if (!fs.existsSync(OUTPUT_DIR)) {
		fs.mkdirSync(OUTPUT_DIR, { recursive: true })
	}

	// ページに分割
	const pages = splitIntoPages(menuItems, ITEMS_PER_PAGE)
	const totalPages = pages.length
	console.log(`${totalPages}ページに分割しました\n`)

	// Puppeteerブラウザを起動
	console.log('ブラウザを起動中...')
	const browser = await puppeteer.launch({
		headless: true, // Puppeteer 21/24 の両方で扱える設定に固定する
		args: ['--no-sandbox', '--disable-setuid-sandbox'],
	})
	console.log('ブラウザ起動完了')

	try {
		// 各ページを画像に変換
		for (let i = 0; i < pages.length; i++) {
			const pageNumber = i + 1
			const pageItems = pages[i]

			console.log(
				`\nページ ${pageNumber}/${totalPages} を生成中... (${pageItems.length}アイテム)`,
			)

			// HTMLを生成
			const html = renderMenuBoardToHtml(pageItems, pageNumber, totalPages)

			// ファイル名を決定
			const fileName = totalPages === 1 ? 'menu.jpg' : `menu_${pageNumber}.jpg`
			const outputPath = path.join(OUTPUT_DIR, fileName)

			// 画像を生成
			await generateImage(html, outputPath, browser)
		}

		console.log('\nブラウザを終了中...')
	} finally {
		// Puppeteerのclose()でクリーンアップを行う
		await browser.close()
	}

	console.log('\n=== 完了 ===')
	console.log(`出力先: ${OUTPUT_DIR}`)
}

// エントリポイント
main().catch((error) => {
	console.error('エラーが発生しました:', error.message)
	process.exit(1)
})
