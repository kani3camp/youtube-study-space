// ビルドした各言語の出力で、JavaScript から抜き出された著作権表示が
// 全部 third-party-licenses.txt に入っているかを確かめる。`pnpm build` の最後に動く。
import assert from 'node:assert/strict';
import { globSync, readFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { embeddedNotices } from './collect.ts';

const build = resolve(import.meta.dirname, '../../build');
const pages = globSync('{.,*}/assets/js', { cwd: build }).map((dir) => join(build, dir, '../..'));
assert.ok(pages.length > 0, 'ビルドした出力がありません');
for (const page of pages) {
	const licenses = readFileSync(join(page, 'third-party-licenses.txt'), 'utf8');
	const files = globSync('assets/js/*.LICENSE.txt', { cwd: page });
	assert.ok(files.length > 0, `著作権表示のファイルがありません: ${dirname(page)}`);
	for (const notice of embeddedNotices(files.map((file) => readFileSync(join(page, file), 'utf8'))))
		assert.ok(
			licenses.includes(notice),
			`条文の一覧に入っていない著作権表示があります:\n${notice}`
		);
}
console.log(`条文の一覧を確かめました（${pages.length}言語）`);
