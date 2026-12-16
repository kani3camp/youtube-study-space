import { spawnSync } from 'node:child_process'
import * as fs from 'node:fs'
import * as os from 'node:os'
import * as path from 'node:path'
import type { SiteMenuData } from '../types'
import { serializeMenuData } from './menu-export'

/** サイト（docs-site）の中での置き場所 */
export const SITE_DATA_FILE = 'src/data/menu.json'
export const SITE_IMAGE_FILES_DIR = 'static/img/menu'

const IMAGE_FILE_PATTERN = /\.(svg|png|webp|jpg)$/

/** このリポジトリのdocs-site。書き出しの既定の出力先であり、検査スクリプトの置き場所でもある。 */
export const DEFAULT_SITE_DIR = path.resolve(__dirname, '../../../../docs-site')
const CHECK_SCRIPT = path.join(
	DEFAULT_SITE_DIR,
	'scripts',
	'check-menu-data.ts',
)

/** 書き出し済みのデータを読む。なければnull。 */
export function readExistingMenuData(siteDir: string): SiteMenuData | null {
	const file = path.join(siteDir, SITE_DATA_FILE)
	if (!fs.existsSync(file)) return null
	try {
		return JSON.parse(fs.readFileSync(file, 'utf8')) as SiteMenuData
	} catch (error) {
		throw new Error(
			`${file} を読めません。直すか削除してからやり直してください: ${(error as Error).message}`,
		)
	}
}

/**
 * docs-siteの検査（番号の重複・欠け、絵のファイルの過不足など）を実行する。
 * 見本かどうかは問わず、データの形だけを調べる。
 */
export function runSiteCheck(siteDir: string): void {
	const result = spawnSync(
		process.execPath,
		['--no-warnings', CHECK_SCRIPT, '--site-dir', siteDir, '--structure-only'],
		{ encoding: 'utf8' },
	)
	if (result.error) {
		throw new Error(`検査を実行できませんでした: ${result.error.message}`)
	}
	if (result.status !== 0) {
		throw new Error(
			`書き出したデータの検査に失敗しました。サイトのファイルは変更していません:\n${result.stderr || result.stdout}`,
		)
	}
}

/**
 * データと絵をサイトへ書く。
 * まず一時ディレクトリへ書いて検査し、通ったときだけ本物の場所を書き換える。
 * 前回の絵のうち、今回使わないものは消す。
 */
export function writeSiteFiles(
	siteDir: string,
	data: SiteMenuData,
	assets: Map<string, Uint8Array>,
): void {
	const stage = fs.mkdtempSync(path.join(os.tmpdir(), 'menu-export-'))
	try {
		writeTree(stage, data, assets)
		runSiteCheck(stage)
		writeTree(siteDir, data, assets)
		const imageDir = path.join(siteDir, SITE_IMAGE_FILES_DIR)
		for (const file of fs.readdirSync(imageDir)) {
			// 絵ではないファイル（Biomeの設定など）は消さない。
			if (IMAGE_FILE_PATTERN.test(file) && !assets.has(file)) {
				fs.rmSync(path.join(imageDir, file), { recursive: true, force: true })
			}
		}
	} finally {
		fs.rmSync(stage, { recursive: true, force: true })
	}
}

function writeTree(
	root: string,
	data: SiteMenuData,
	assets: Map<string, Uint8Array>,
): void {
	const imageDir = path.join(root, SITE_IMAGE_FILES_DIR)
	fs.mkdirSync(imageDir, { recursive: true })
	fs.mkdirSync(path.dirname(path.join(root, SITE_DATA_FILE)), {
		recursive: true,
	})
	for (const [fileName, bytes] of assets) {
		fs.writeFileSync(path.join(imageDir, fileName), bytes)
	}
	fs.writeFileSync(path.join(root, SITE_DATA_FILE), serializeMenuData(data))
}
