import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import * as fs from 'node:fs';
import * as os from 'node:os';
import * as path from 'node:path';
import { describe, it } from 'node:test';
import {
	detectImageKind,
	findReleaseProblems,
	isReleaseBuild,
	type MenuData,
	parseMenuData,
	validateMenuData,
} from './menu-data.ts';
import { findImageFileProblems } from './menu-files.ts';
import { localizedName, orderCommand } from './menu-text.ts';

const item = (number: number, code: string, names = { ja: `品${number}` }) => ({
	number,
	code,
	names,
	image: `img/menu/${code}.png`,
});

const sampleData = (): MenuData => ({
	schemaVersion: 1,
	dataset: 'sample',
	items: [item(1, 'sample-a'), item(2, 'sample-b'), item(3, 'sample-c')],
});

const realData = (): MenuData => ({
	schemaVersion: 1,
	dataset: 'real',
	items: [item(1, 'a'), item(2, 'b'), item(3, 'c')],
});

const PNG = Uint8Array.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0]);
const WEBP = Uint8Array.from([
	0x52, 0x49, 0x46, 0x46, 1, 2, 3, 4, 0x57, 0x45, 0x42, 0x50, 0x56, 0x50, 0x38, 0x20,
]);

describe('validateMenuData', () => {
	it('正しいデータは問題なし', () => {
		assert.deepEqual(validateMenuData(sampleData()), []);
		assert.deepEqual(validateMenuData(realData()), []);
	});

	it('番号の重複を見つける', () => {
		const data = realData();
		data.items[2].number = 2;
		const errors = validateMenuData(data);
		assert.ok(errors.some((e) => e.includes('番号 2 が重複')));
	});

	it('番号が抜けていても、201 番から始まっていても通る', () => {
		const gap = realData();
		gap.items[2].number = 5;
		assert.deepEqual(validateMenuData(gap), []);

		const seasonal = realData();
		seasonal.items.forEach((entry, i) => {
			entry.number = 201 + i;
		});
		assert.deepEqual(validateMenuData(seasonal), []);

		const mixed = realData();
		mixed.items[0].number = 3;
		mixed.items[1].number = 20;
		mixed.items[2].number = 1000;
		assert.deepEqual(validateMenuData(mixed), []);
	});

	it('並び順は問わず、書かれた番号をそのまま正本にする', () => {
		const data = realData();
		data.items.reverse();
		assert.deepEqual(validateMenuData(data), []);
		assert.deepEqual(
			parseMenuData(data).items.map((entry) => entry.number),
			[3, 2, 1]
		);
	});

	it('0 や小数や文字列の番号を受け付けない', () => {
		for (const bad of [0, -1, 1.5, '2']) {
			const data = realData() as unknown as { items: { number: unknown }[] };
			data.items[1].number = bad;
			assert.notDeepEqual(validateMenuData(data), [], `number=${String(bad)}`);
		}
	});

	it('code の重複を見つける', () => {
		const data = realData();
		data.items[1].code = 'a';
		assert.ok(validateMenuData(data).some((e) => e.includes('code "a" が重複')));
	});

	it('日本語の名前が空なら失敗する', () => {
		const data = realData();
		data.items[0].names.ja = '  ';
		assert.ok(validateMenuData(data).some((e) => e.includes('names.ja')));
	});

	it('外国語の名前が空文字だと失敗する（名前がない言語は項目ごと省く）', () => {
		const data = realData();
		data.items[0].names = { ja: '紅茶', en: '' };
		assert.ok(validateMenuData(data).some((e) => e.includes('names.en')));
	});

	it('未知の言語や未知の項目を見つける（綴りの間違いを黙って通さない）', () => {
		const data = realData() as unknown as { items: Record<string, unknown>[] };
		data.items[0].names = { ja: '紅茶', fr: 'thé' };
		data.items[1].nmae = 'typo';
		const errors = validateMenuData(data);
		assert.ok(errors.some((e) => e.includes('未知の言語 "fr"')));
		assert.ok(errors.some((e) => e.includes('未知の項目 "nmae"')));
	});

	it('絵のパスは img/menu/ の下の PNG か WebP だけを許す（SVG は断る）', () => {
		for (const ok of ['img/menu/a.png', 'img/menu/a-b_1.webp']) {
			const data = realData();
			data.items[0].image = ok;
			assert.deepEqual(validateMenuData(data), [], ok);
		}
		for (const bad of [
			'https://example.com/a.png',
			'../a.png',
			'img/menu/a.gif',
			'img/menu/a.jpg',
			'img/menu/a.svg',
			'img/menu/a.SVG',
			'img/menu/x/y.png',
			'static/img/menu/a.png',
		]) {
			const data = realData();
			data.items[0].image = bad;
			assert.notDeepEqual(validateMenuData(data), [], bad);
		}
	});

	it('品が 0 件のデータは通る', () => {
		assert.deepEqual(validateMenuData({ ...realData(), items: [] }), []);
		assert.deepEqual(validateMenuData({ ...sampleData(), items: [] }), []);
	});

	it('items が配列でない、未知の schemaVersion を受け付けない', () => {
		assert.notDeepEqual(validateMenuData({ ...realData(), items: null }), []);
		assert.notDeepEqual(validateMenuData({ ...realData(), schemaVersion: 2 }), []);
		assert.notDeepEqual(validateMenuData(null), []);
	});
});

describe('見本と本物の混在', () => {
	it('見本のデータに本物らしい品が混ざると失敗する', () => {
		const data = sampleData();
		data.items[1].code = 'real-tea';
		assert.ok(validateMenuData(data).some((e) => e.includes('本物らしい品')));
	});

	it('本物のデータに見本の品が混ざると失敗する', () => {
		const data = realData();
		data.items[1].code = 'sample-b';
		assert.ok(validateMenuData(data).some((e) => e.includes('見本の品')));
	});
});

describe('findReleaseProblems', () => {
	it('見本のままのデータは公開できない', () => {
		assert.notDeepEqual(findReleaseProblems(sampleData()), []);
	});

	it('本物のデータは、0 件でも公開できる', () => {
		assert.deepEqual(findReleaseProblems(realData()), []);
		assert.deepEqual(findReleaseProblems({ ...realData(), items: [] }), []);
	});
});

describe('isReleaseBuild', () => {
	const ci = { GITHUB_ACTIONS: 'true' };
	const deployRef =
		'kani3camp/youtube-study-space/.github/workflows/deploy-docs.yml@refs/heads/dev';

	it('サイトを公開するワークフローは、どのブランチ・どの起動方法でも公開用', () => {
		assert.equal(
			isReleaseBuild({
				...ci,
				GITHUB_WORKFLOW_REF: deployRef,
				GITHUB_EVENT_NAME: 'workflow_dispatch',
				GITHUB_REF: 'refs/heads/dev',
			}),
			true
		);
		assert.equal(
			isReleaseBuild({
				...ci,
				GITHUB_WORKFLOW_REF: deployRef.replace('refs/heads/dev', 'refs/heads/main'),
				GITHUB_EVENT_NAME: 'push',
				GITHUB_REF: 'refs/heads/main',
			}),
			true
		);
	});

	it('main / release への push は公開用', () => {
		for (const ref of ['refs/heads/main', 'refs/heads/release']) {
			assert.equal(
				isReleaseBuild({ ...ci, GITHUB_REF: ref, GITHUB_EVENT_NAME: 'push' }),
				true,
				ref
			);
		}
	});

	it('main / release を base にした PR は公開用（リリースの PR で止める）', () => {
		for (const base of ['main', 'release']) {
			assert.equal(
				isReleaseBuild({ ...ci, GITHUB_BASE_REF: base, GITHUB_REF: 'refs/pull/9/merge' }),
				true,
				base
			);
		}
	});

	it('検証用に手動で動かした別のワークフローや、dev 向けの実行は公開用ではない', () => {
		assert.equal(
			isReleaseBuild({
				...ci,
				GITHUB_WORKFLOW_REF:
					'kani3camp/youtube-study-space/.github/workflows/ci.yml@refs/heads/dev',
				GITHUB_EVENT_NAME: 'workflow_dispatch',
				GITHUB_REF: 'refs/heads/dev',
			}),
			false
		);
		assert.equal(
			isReleaseBuild({
				...ci,
				GITHUB_BASE_REF: 'dev',
				GITHUB_REF: 'refs/pull/9/merge',
				GITHUB_EVENT_NAME: 'pull_request',
			}),
			false
		);
		assert.equal(
			isReleaseBuild({ ...ci, GITHUB_REF: 'refs/heads/dev', GITHUB_EVENT_NAME: 'push' }),
			false
		);
	});

	it('手元（GitHub Actions 以外）は公開用ではない', () => {
		assert.equal(isReleaseBuild({ GITHUB_REF: 'refs/heads/main' }), false);
	});
});

describe('detectImageKind', () => {
	it('先頭のバイトで PNG と WebP を見分ける', () => {
		assert.equal(detectImageKind(PNG), 'png');
		assert.equal(detectImageKind(WEBP), 'webp');
	});

	it('SVG・空・短すぎる・別の形式は null', () => {
		const encoder = new TextEncoder();
		assert.equal(
			detectImageKind(encoder.encode('<svg xmlns="http://www.w3.org/2000/svg"/>')),
			null
		);
		assert.equal(detectImageKind(new Uint8Array(0)), null);
		assert.equal(detectImageKind(PNG.slice(0, 4)), null);
		assert.equal(detectImageKind(Uint8Array.from([0xff, 0xd8, 0xff, 0xe0])), null);
	});
});

describe('findImageFileProblems', () => {
	const withSite = (
		files: Record<string, Uint8Array | string>,
		run: (siteDir: string) => void,
		setup?: (imageDir: string) => void
	): void => {
		const siteDir = fs.mkdtempSync(path.join(os.tmpdir(), 'menu-files-test-'));
		try {
			const imageDir = path.join(siteDir, 'static', 'img', 'menu');
			fs.mkdirSync(imageDir, { recursive: true });
			for (const [name, content] of Object.entries(files)) {
				fs.writeFileSync(path.join(imageDir, name), content);
			}
			setup?.(imageDir);
			run(siteDir);
		} finally {
			fs.rmSync(siteDir, { recursive: true, force: true });
		}
	};
	const allPng = { 'a.png': PNG, 'b.png': PNG, 'c.png': PNG };

	it('過不足のない PNG だけなら問題なし', () => {
		withSite(allPng, (siteDir) => {
			assert.deepEqual(findImageFileProblems(realData(), siteDir), []);
		});
	});

	it('WebP も通す', () => {
		withSite({ 'a.webp': WEBP, 'b.png': PNG, 'c.png': PNG }, (siteDir) => {
			const data = realData();
			data.items[0].image = 'img/menu/a.webp';
			assert.deepEqual(findImageFileProblems(data, siteDir), []);
		});
	});

	it('絵のファイルがない、使われていないファイルがあると見つける', () => {
		withSite({ 'a.png': PNG, 'b.png': PNG, 'old.png': PNG }, (siteDir) => {
			const problems = findImageFileProblems(realData(), siteDir);
			assert.ok(problems.some((e) => e.includes('c: 絵のファイル img/menu/c.png がありません')));
			assert.ok(problems.some((e) => e.includes('old.png はどの品からも使われていません')));
		});
	});

	it('拡張子と中身が合わないファイルを見つける（SVG を .png の名前にしても通さない）', () => {
		withSite(
			{ ...allPng, 'b.png': '<svg xmlns="http://www.w3.org/2000/svg"></svg>' },
			(siteDir) => {
				const problems = findImageFileProblems(realData(), siteDir);
				assert.ok(
					problems.some((e) => e.includes('b:') && e.includes('中身が .png ではありません'))
				);
			}
		);
		withSite({ ...allPng, 'c.png': WEBP }, (siteDir) => {
			assert.ok(findImageFileProblems(realData(), siteDir).some((e) => e.includes('c:')));
		});
	});

	it('SVG のファイルが置かれていると、使われていなくても断る', () => {
		withSite({ ...allPng, 'x.svg': '<svg/>', 'Y.SVG': '<svg/>' }, (siteDir) => {
			const problems = findImageFileProblems(realData(), siteDir);
			assert.ok(problems.some((e) => e.includes('x.svg') && e.includes('SVG は置けません')));
			assert.ok(problems.some((e) => e.includes('Y.SVG') && e.includes('SVG は置けません')));
		});
	});

	it('シンボリックリンクとディレクトリは絵として認めない', () => {
		withSite(
			{ 'a.png': PNG, 'c.png': PNG },
			(siteDir) => {
				const problems = findImageFileProblems(realData(), siteDir);
				assert.ok(
					problems.some((e) => e.includes('b:') && e.includes('通常のファイルではありません'))
				);
			},
			(imageDir) => {
				const outside = path.join(imageDir, '..', 'outside.png');
				fs.writeFileSync(outside, PNG);
				fs.symlinkSync(outside, path.join(imageDir, 'b.png'));
			}
		);
		withSite(
			{ 'a.png': PNG, 'c.png': PNG },
			(siteDir) => {
				const problems = findImageFileProblems(realData(), siteDir);
				assert.ok(
					problems.some((e) => e.includes('b:') && e.includes('通常のファイルではありません'))
				);
			},
			(imageDir) => {
				fs.mkdirSync(path.join(imageDir, 'b.png'));
			}
		);
	});

	it('品が 0 件でも、絵のディレクトリがなくても通る。ファイルが残っていれば見つける', () => {
		const empty = { ...realData(), items: [] };
		withSite({}, (siteDir) => {
			assert.deepEqual(findImageFileProblems(empty, siteDir), []);
		});
		const bare = fs.mkdtempSync(path.join(os.tmpdir(), 'menu-files-test-'));
		try {
			assert.deepEqual(findImageFileProblems(empty, bare), []);
		} finally {
			fs.rmSync(bare, { recursive: true, force: true });
		}
		withSite({ 'a.png': PNG }, (siteDir) => {
			assert.notDeepEqual(findImageFileProblems(empty, siteDir), []);
		});
	});
});

describe('検査スクリプト（check-menu-data.ts）', () => {
	const root = path.resolve(import.meta.dirname, '..', '..');
	const script = path.join(root, 'scripts', 'check-menu-data.ts');

	const run = (
		data: unknown,
		args: string[] = [],
		env: Record<string, string> = {}
	): { status: number; output: string } => {
		const siteDir = fs.mkdtempSync(path.join(os.tmpdir(), 'menu-script-test-'));
		try {
			fs.mkdirSync(path.join(siteDir, 'src', 'data'), { recursive: true });
			fs.mkdirSync(path.join(siteDir, 'static', 'img', 'menu'), { recursive: true });
			fs.writeFileSync(path.join(siteDir, 'src', 'data', 'menu.json'), JSON.stringify(data));
			const items = (data as MenuData).items ?? [];
			for (const entry of items) {
				fs.writeFileSync(path.join(siteDir, 'static', entry.image), PNG);
			}
			const cleanEnv = { PATH: process.env.PATH ?? '', ...env };
			try {
				const output = execFileSync(
					process.execPath,
					['--no-warnings', script, '--site-dir', siteDir, ...args],
					{ env: cleanEnv, stdio: 'pipe', encoding: 'utf8' }
				);
				return { status: 0, output };
			} catch (error) {
				const failure = error as { status: number; stderr: string; stdout: string };
				return { status: failure.status, output: `${failure.stdout}${failure.stderr}` };
			}
		} finally {
			fs.rmSync(siteDir, { recursive: true, force: true });
		}
	};

	it('見本のデータは通常の実行では通り、--release では落ちる', () => {
		assert.equal(run(sampleData()).status, 0);
		const released = run(sampleData(), ['--release']);
		assert.equal(released.status, 1);
		assert.match(released.output, /見本のまま/);
	});

	it('公開用のワークフロー（手動実行を含む）と main 向けの PR では、見本のままだと落ちる', () => {
		const deploy = run(sampleData(), [], {
			GITHUB_ACTIONS: 'true',
			GITHUB_WORKFLOW_REF: 'o/r/.github/workflows/deploy-docs.yml@refs/heads/dev',
			GITHUB_EVENT_NAME: 'workflow_dispatch',
		});
		assert.equal(deploy.status, 1);
		assert.equal(
			run(sampleData(), [], { GITHUB_ACTIONS: 'true', GITHUB_BASE_REF: 'main' }).status,
			1
		);
	});

	it('検証用に手動で動かした別のワークフローでは、見本のままでも落ちない', () => {
		const result = run(sampleData(), [], {
			GITHUB_ACTIONS: 'true',
			GITHUB_WORKFLOW_REF: 'o/r/.github/workflows/ci.yml@refs/heads/dev',
			GITHUB_EVENT_NAME: 'workflow_dispatch',
			GITHUB_REF: 'refs/heads/dev',
		});
		assert.equal(result.status, 0);
	});

	it('本物のデータは --release でも通り、0 件でも通る', () => {
		assert.equal(run(realData(), ['--release']).status, 0);
		assert.equal(run({ ...realData(), items: [] }, ['--release']).status, 0);
	});

	it('番号の重複は落ちる', () => {
		const data = realData();
		data.items[1].number = 1;
		const result = run(data);
		assert.equal(result.status, 1);
		assert.match(result.output, /重複/);
	});
});

describe('localizedName', () => {
	const tea = item(1, 'tea', { ja: '紅茶', en: 'Tea' } as { ja: string });
	it('その言語の名前があればそれを出す', () => {
		assert.deepEqual(localizedName(tea, 'en'), { text: 'Tea', lang: 'en' });
		assert.deepEqual(localizedName(tea, 'ja'), { text: '紅茶', lang: 'ja' });
	});
	it('外国語の名前がなければ日本語の名前を出し、言語は ja とする', () => {
		assert.deepEqual(localizedName(tea, 'ko'), { text: '紅茶', lang: 'ja' });
		assert.deepEqual(localizedName(tea, 'zh-Hant'), { text: '紅茶', lang: 'ja' });
	});
});

describe('orderCommand', () => {
	it('データの番号をそのまま使う', () => {
		assert.equal(orderCommand(5), '!order 5');
		assert.equal(orderCommand(201), '!order 201');
	});
});

describe('リポジトリのメニューのデータ', () => {
	const root = path.resolve(import.meta.dirname, '..', '..');
	it('src/data/menu.json は検査を通り、絵のファイルが過不足なくある', () => {
		const data = parseMenuData(
			JSON.parse(fs.readFileSync(path.join(root, 'src/data/menu.json'), 'utf8'))
		);
		assert.deepEqual(findImageFileProblems(data, root), []);
	});
});
