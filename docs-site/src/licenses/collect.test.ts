import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { after, test } from 'node:test';
import { collectLicenses, embeddedNotices, packageRoot, renderLicenses } from './collect.ts';

const mit = 'Permission is hereby granted, ... OR THE USE OR OTHER DEALINGS IN THE\nSOFTWARE.';
const base = mkdtempSync(join(tmpdir(), 'licenses-'));
after(() => rmSync(base, { recursive: true }));

function addPackage(name: string, files: Record<string, string>) {
	const root = join(base, 'node_modules', name);
	const manifest = JSON.stringify({ name, version: '1.0.0', license: 'MIT' });
	for (const [file, text] of Object.entries({ 'package.json': manifest, ...files })) {
		mkdirSync(dirname(join(root, file)), { recursive: true });
		writeFileSync(join(root, file), text);
	}
	return root;
}

test('モジュールの場所から、属するパッケージを見つける', () => {
	const root = addPackage('@scope/dual', { 'esm/package.json': '{"type":"module"}' });
	assert.equal(packageRoot(join(root, 'esm/index.js')), root);
	assert.equal(packageRoot(join(base, 'src/index.ts')), null);
});

test('条文・NOTICE・README・補った条文を、名前の順に1回ずつ載せる', () => {
	const file = addPackage('b-file', { LICENSE: 'license text', NOTICE: 'notice text' });
	const readme = addPackage('a-readme', {
		'README.md': `# a\n\n## License\n\n${mit}\n\n## Other\n\nno`,
	});
	const supplied = addPackage('c-none', {});
	const licenses = collectLicenses([file, supplied, readme, file], {
		'c-none@1.0.0': 'supplied text',
	});
	assert.deepEqual(
		licenses.map(({ name, text }) => [name, text]),
		[
			['a-readme', mit],
			['b-file', 'license text\n\nnotice text'],
			['c-none', 'supplied text'],
		]
	);
	assert.match(renderLicenses(licenses), /b-file 1\.0\.0\nLicense: MIT\n=+\n\nlicense text/);
});

test('条文が見つからないパッケージがあれば、名前を示して止める', () => {
	const roots = [
		addPackage('no-text', { 'README.md': '## License\n\nMIT' }),
		addPackage('cut-text', { 'README.md': '## License\n\nPermission is hereby granted, ...' }),
		addPackage('notice-only', { NOTICE: 'notice text' }),
	];
	assert.throws(
		() => collectLicenses(roots, { 'no-text@0.9.0': 'old text' }),
		/cut-text@1\.0\.0, no-text@1\.0\.0, notice-only@1\.0\.0/
	);
});

test('コードの中から抜き出された著作権表示を、重なりを除いて載せる', () => {
	const notices = embeddedNotices(['/*! b */\n\n/** a\n * x */', '/*! b */\n']);
	assert.deepEqual(notices, ['/*! b */', '/** a\n * x */']);
	assert.match(renderLicenses([], notices), /Notices found in the bundled code[\s\S]*\/\*! b \*\//);
});
