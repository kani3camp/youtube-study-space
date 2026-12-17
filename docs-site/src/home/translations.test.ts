import assert from 'node:assert/strict';
import * as fs from 'node:fs';
import * as path from 'node:path';
import { describe, it } from 'node:test';

const siteDir = path.resolve(import.meta.dirname, '../..');

/** 文の中に値を差し込むキーと、その差し込み口。ここにないキーは、差し込み口を持たない。 */
const placeholders: Record<string, string[]> = {
	'homepage.withTask': ['{command}'],
	'homepage.copyFailedStatus': ['{command}'],
};

/** トップページが `<Translate id="…">` と `translate({ id: '…' })` で使っている、すべての文のキー。 */
function usedKeys(): string[] {
	const files = ['src/pages/index.tsx', ...fs.globSync('src/home/**/*.tsx', { cwd: siteDir })];
	const keys = files.flatMap((file) => {
		const source = fs.readFileSync(path.join(siteDir, file), 'utf8');
		const found = [
			...source.matchAll(/(?:<Translate\s+id=|translate\(\s*\{\s*id:\s*)["']([^"']+)/g),
		];
		const calls = source.match(/<Translate\b|\btranslate\(/g) ?? [];
		assert.equal(found.length, calls.length, `${file}: 文のキーは先頭の id に文字列で書く`);
		return found.map((match) => match[1]);
	});
	return [...new Set(keys)].sort();
}

// 訳がない文は、ビルドが通ったまま日本語で表示されるため、ここで見つける。
describe('トップページの文は、どの言語でも過不足なく訳されている', () => {
	const used = usedKeys();

	for (const locale of ['en', 'ko', 'zh-Hant']) {
		const file = path.join(siteDir, 'i18n', locale, 'code.json');
		const messages: Record<string, { message: string }> = JSON.parse(fs.readFileSync(file, 'utf8'));

		it(`${locale}: 使う文がすべてあり、空でなく、差し込み口が合う`, () => {
			assert.ok(used.length > 0);
			for (const key of used) {
				const message = messages[key]?.message ?? '';
				assert.notEqual(message.trim(), '', `${key} の訳がない`);
				assert.deepEqual(message.match(/\{\w+\}/g) ?? [], placeholders[key] ?? [], key);
			}
		});

		it(`${locale}: 使っていないトップページの文が残っていない`, () => {
			const translated = Object.keys(messages).filter((key) => key.startsWith('homepage.'));
			assert.deepEqual(
				translated.filter((key) => !used.includes(key)),
				[]
			);
		});
	}
});

// 手順の絵は、配信画面の絵（1200×675）の中の札の位置を前提にCSSで切り出す。
// 別の大きさの絵に差し替えると切り出しがずれるため、ここで見つける。
describe('配信画面の絵', () => {
	const image = fs.readFileSync(path.join(siteDir, 'static/img/readme-hero.webp'));

	it('1200×675で、トップページを重くしない大きさに収まっている', () => {
		assert.equal(image.toString('ascii', 0, 4), 'RIFF');
		assert.equal(image.toString('ascii', 8, 12), 'WEBP');
		const format = image.toString('ascii', 12, 16);
		const size =
			format === 'VP8X'
				? [image.readUIntLE(24, 3) + 1, image.readUIntLE(27, 3) + 1]
				: format === 'VP8 '
					? [image.readUInt16LE(26) & 0x3fff, image.readUInt16LE(28) & 0x3fff]
					: [(image.readUInt32LE(21) & 0x3fff) + 1, ((image.readUInt32LE(21) >> 14) & 0x3fff) + 1];
		assert.deepEqual(size, [1200, 675]);
		assert.ok(image.length <= 150 * 1024, `${image.length} バイトは大きすぎる`);
	});
});
