import assert from 'node:assert/strict';
import * as fs from 'node:fs';
import * as path from 'node:path';
import { describe, it } from 'node:test';
import {
	findImageFileProblems,
	findReleaseProblems,
	isReleaseBuild,
	type MenuData,
	parseMenuData,
	validateMenuData,
} from './menu-data.ts';
import { localizedName, orderCommand } from './menu-text.ts';

const item = (number: number, code: string, names = { ja: `品${number}` }) => ({
	number,
	code,
	names,
	image: `img/menu/${code}.svg`,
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

describe('validateMenuData', () => {
	it('番号が 1 から続いている正しいデータは問題なし', () => {
		assert.deepEqual(validateMenuData(sampleData()), []);
		assert.deepEqual(validateMenuData(realData()), []);
	});

	it('番号の重複を見つける', () => {
		const data = realData();
		data.items[2].number = 2;
		const errors = validateMenuData(data);
		assert.ok(errors.some((e) => e.includes('番号 2 が重複')));
	});

	it('番号が抜けていても、201 番から始まっていても通る（昇順であればよい）', () => {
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

	it('0 や小数や文字列の番号を受け付けない', () => {
		for (const bad of [0, -1, 1.5, '2']) {
			const data = realData() as unknown as { items: { number: unknown }[] };
			data.items[1].number = bad;
			assert.notDeepEqual(validateMenuData(data), [], `number=${String(bad)}`);
		}
	});

	it('並び順が番号の昇順でないと失敗する（並びから番号を振り直さないため、食い違いを許さない）', () => {
		const data = realData();
		data.items.reverse();
		assert.ok(validateMenuData(data).some((e) => e.includes('昇順')));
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

	it('絵のパスは img/menu/ の下だけを許す', () => {
		for (const bad of [
			'https://example.com/a.svg',
			'../a.svg',
			'img/menu/a.gif',
			'img/menu/x/y.svg',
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

	it('本物のデータは公開できる', () => {
		assert.deepEqual(findReleaseProblems(realData()), []);
	});
});

describe('isReleaseBuild', () => {
	const ci = { GITHUB_ACTIONS: 'true' };
	it('main / release への push は公開用', () => {
		assert.equal(
			isReleaseBuild({ ...ci, GITHUB_REF: 'refs/heads/main', GITHUB_EVENT_NAME: 'push' }),
			true
		);
		assert.equal(
			isReleaseBuild({ ...ci, GITHUB_REF: 'refs/heads/release', GITHUB_EVENT_NAME: 'push' }),
			true
		);
	});
	it('main / release を base にした PR は公開用（リリースの PR で止める）', () => {
		assert.equal(
			isReleaseBuild({ ...ci, GITHUB_BASE_REF: 'main', GITHUB_REF: 'refs/pull/9/merge' }),
			true
		);
		assert.equal(
			isReleaseBuild({ ...ci, GITHUB_BASE_REF: 'release', GITHUB_REF: 'refs/pull/9/merge' }),
			true
		);
	});
	it('手動実行（サイトの公開）はどのブランチでも公開用', () => {
		assert.equal(
			isReleaseBuild({
				...ci,
				GITHUB_EVENT_NAME: 'workflow_dispatch',
				GITHUB_REF: 'refs/heads/dev',
			}),
			true
		);
	});
	it('dev 向けの PR や dev への push は公開用ではない', () => {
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

describe('findImageFileProblems', () => {
	it('絵のファイルが足りない、または余っていると見つける', () => {
		const data = realData();
		const problems = findImageFileProblems(data, ['a.svg', 'b.svg', 'old.svg']);
		assert.ok(problems.some((e) => e.includes('c: 絵のファイル img/menu/c.svg がありません')));
		assert.ok(problems.some((e) => e.includes('old.svg はどの品からも使われていません')));
		assert.deepEqual(findImageFileProblems(data, ['a.svg', 'b.svg', 'c.svg']), []);
	});

	it('絵ではないファイル（設定ファイルなど）は余りとして数えない', () => {
		assert.deepEqual(
			findImageFileProblems(realData(), ['a.svg', 'b.svg', 'c.svg', 'biome.json']),
			[]
		);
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
	});
});

describe('リポジトリのメニューのデータ', () => {
	const root = path.resolve(import.meta.dirname, '..', '..');
	it('src/data/menu.json は検査を通り、絵のファイルが過不足なくある', () => {
		const data = parseMenuData(
			JSON.parse(fs.readFileSync(path.join(root, 'src/data/menu.json'), 'utf8'))
		);
		const files = fs.readdirSync(path.join(root, 'static/img/menu'));
		assert.deepEqual(findImageFileProblems(data, files), []);
	});
});
