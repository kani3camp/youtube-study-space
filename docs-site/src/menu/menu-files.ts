import * as fs from 'node:fs';
import * as path from 'node:path';
import { detectImageKind, MENU_IMAGE_DIR, type MenuData } from './menu-data.ts';

/**
 * `menu.json` が指す絵のファイルと、`static/img/menu/` の中身の食い違いを返す。空なら問題なし。
 * - 参照先は、このディレクトリの中の通常のファイル（シンボリックリンクは不可）であること
 * - 拡張子と先頭のバイトが合っていること（PNG か WebP）
 * - どの品からも使われていないファイルや、SVG がないこと
 */
export function findImageFileProblems(data: MenuData, siteDir: string): string[] {
	const errors: string[] = [];
	const imageDir = path.join(siteDir, 'static', ...MENU_IMAGE_DIR.split('/'));
	const entries = fs.existsSync(imageDir) ? fs.readdirSync(imageDir) : [];
	const referenced = new Set<string>();

	for (const item of data.items) {
		const fileName = path.posix.basename(item.image);
		referenced.add(fileName);
		const filePath = path.join(imageDir, fileName);
		let stat: fs.Stats;
		try {
			stat = fs.lstatSync(filePath);
		} catch {
			errors.push(`${item.code}: 絵のファイル ${item.image} がありません`);
			continue;
		}
		if (!stat.isFile()) {
			errors.push(`${item.code}: ${item.image} は通常のファイルではありません`);
			continue;
		}
		const expected = fileName.endsWith('.webp') ? 'webp' : 'png';
		const actual = detectImageKind(fs.readFileSync(filePath));
		if (actual !== expected) {
			errors.push(`${item.code}: ${item.image} の中身が .${expected} ではありません`);
		}
	}

	for (const entry of entries) {
		if (/\.svg$/i.test(entry)) {
			errors.push(
				`static/${MENU_IMAGE_DIR}/${entry}: SVG は置けません。PNG か WebP にしてください`
			);
		} else if (!referenced.has(entry)) {
			errors.push(
				`static/${MENU_IMAGE_DIR}/${entry} はどの品からも使われていません。消してください`
			);
		}
	}
	return errors;
}
