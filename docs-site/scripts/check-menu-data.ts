/**
 * メニューのページのデータ（src/data/menu.json）と絵（static/img/menu/）を検査する。
 * `pnpm build` の前に走り、番号の重複・欠け、絵の過不足、見本の混入を見つけると失敗する。
 *
 *   node scripts/check-menu-data.ts                  通常の検査。公開へつながる CI では、見本のままだと失敗する
 *   node scripts/check-menu-data.ts --release        公開用の検査。見本のままだと失敗する
 *   node scripts/check-menu-data.ts --structure-only 形だけを調べる（書き出しツールが使う）
 *   --site-dir <dir>                                 docs-site 以外の場所を調べる（<dir>/src/data/menu.json）
 */
import * as fs from 'node:fs';
import * as path from 'node:path';
import {
	findImageFileProblems,
	findReleaseProblems,
	isReleaseBuild,
	MENU_IMAGE_DIR,
	parseMenuData,
	validateMenuData,
} from '../src/menu/menu-data.ts';

const args = process.argv.slice(2);
const flag = (name: string): boolean => args.includes(name);
const siteDirIndex = args.indexOf('--site-dir');
const siteDir =
	siteDirIndex >= 0
		? path.resolve(args[siteDirIndex + 1] ?? '')
		: path.resolve(import.meta.dirname, '..');

function fail(problems: string[]): never {
	console.error('メニューのデータの検査に失敗しました:');
	for (const problem of problems) console.error(`- ${problem}`);
	process.exit(1);
}

const dataFile = path.join(siteDir, 'src', 'data', 'menu.json');
let raw: unknown;
try {
	raw = JSON.parse(fs.readFileSync(dataFile, 'utf8'));
} catch (error) {
	fail([`${dataFile} を読めません: ${(error as Error).message}`]);
}

const problems = validateMenuData(raw);
if (problems.length > 0) fail(problems);
const data = parseMenuData(raw);

const imageDir = path.join(siteDir, 'static', ...MENU_IMAGE_DIR.split('/'));
const imageFiles = fs.existsSync(imageDir) ? fs.readdirSync(imageDir) : [];
const fileProblems = findImageFileProblems(data, imageFiles);
if (fileProblems.length > 0) fail(fileProblems);

const structureOnly = flag('--structure-only');
if (!structureOnly && (flag('--release') || isReleaseBuild(process.env))) {
	const releaseProblems = findReleaseProblems(data);
	if (releaseProblems.length > 0) fail(releaseProblems);
}

console.log(`メニューのデータは問題ありません（${data.items.length}品、dataset: ${data.dataset}）`);
