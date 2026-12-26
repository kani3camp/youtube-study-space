// できた HTML に、判定より先に Google の解析へつながる記述がないかを確かめる。`pnpm build` の最後に動く。
import assert from 'node:assert/strict';
import { globSync, readFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { earlyConnections } from './early-connections.ts';

const build = resolve(import.meta.dirname, '../../build');
const files = globSync('**/*.html', { cwd: build });
assert.ok(files.length > 0, 'ビルドした HTML がありません');
for (const file of files)
	assert.deepEqual(
		earlyConnections(readFileSync(join(build, file), 'utf8')),
		[],
		`${file}: 判定の前に Google の解析へつながります`
	);
console.log(`解析の読み込みが HTML にないことを確かめました（${files.length}ページ）`);
