/**
 * メニューのページ（/menu）が読む `src/data/menu.json` の形と、その検査。
 *
 * このファイルは Node 単体（型除去）でも動くよう、型注釈と `import type` だけを使う。
 * 書き出し側（tools/menu-image-generator）も、出力を書いたあとにこの検査を通す。
 *
 * 番号（`number`）は並び順から計算し直さず、データに書かれた値をそのまま使う。
 * 今は bot の仕様（`menu` を `code` の昇順に並べた位置）に合わせて 1..N の連番だけを許す。
 * 番号を固定して提供終了の品を残す運用に変えるときは、連番の検査と、提供終了の印の
 * 項目をここに足す。
 */

export const MENU_SCHEMA_VERSION = 1;

/** 名前を持てる言語。`ja` は必須で、ほかは手で足す。 */
export const MENU_LOCALES = ['ja', 'en', 'ko', 'zh-Hant'] as const;
export type MenuLocale = (typeof MENU_LOCALES)[number];

export type MenuNames = { ja: string } & Partial<Record<Exclude<MenuLocale, 'ja'>, string>>;

export type MenuItem = {
	/** `!order` に書く番号。 */
	number: number;
	/** Firestore の `menu` の `code`。品を見分ける鍵で、番号とは別。 */
	code: string;
	names: MenuNames;
	/** サイトのルートからの絵のパス（`img/menu/` の下）。 */
	image: string;
};

/**
 * `real`: 本物のメニュー。どこから作ったか（Firestore か Git のファイルか）は問わない。
 * `sample`: 実環境につながずに試すための見本。公開してはいけない。
 */
export type MenuDataset = 'real' | 'sample';

export type MenuData = {
	schemaVersion: typeof MENU_SCHEMA_VERSION;
	dataset: MenuDataset;
	items: MenuItem[];
};

export const MENU_IMAGE_DIR = 'img/menu';
/** 見本の品の `code` は、必ずこの接頭辞で始める。本物の品はこの接頭辞を使わない。 */
export const SAMPLE_CODE_PREFIX = 'sample-';

const IMAGE_FILE_PATTERN = /\.(svg|png|webp|jpg)$/;
const IMAGE_PATH_PATTERN = /^img\/menu\/[A-Za-z0-9_-]+\.(svg|png|webp|jpg)$/;
const ITEM_KEYS = ['number', 'code', 'names', 'image'];

const isPlainObject = (value: unknown): value is Record<string, unknown> =>
	typeof value === 'object' && value !== null && !Array.isArray(value);

const isNonBlankString = (value: unknown): value is string =>
	typeof value === 'string' && value.trim() !== '';

function validateItem(item: unknown, label: string, errors: string[]): void {
	if (!isPlainObject(item)) {
		errors.push(`${label}: オブジェクトではありません`);
		return;
	}
	for (const key of Object.keys(item)) {
		if (!ITEM_KEYS.includes(key)) {
			errors.push(`${label}: 未知の項目 "${key}" があります`);
		}
	}
	if (!Number.isInteger(item.number) || (item.number as number) < 1) {
		errors.push(`${label}: number は 1 以上の整数にしてください`);
	}
	if (!isNonBlankString(item.code)) {
		errors.push(`${label}: code が空です`);
	}
	if (typeof item.image !== 'string' || !IMAGE_PATH_PATTERN.test(item.image)) {
		errors.push(`${label}: image は ${MENU_IMAGE_DIR}/<名前>.svg などの形にしてください`);
	}
	if (!isPlainObject(item.names)) {
		errors.push(`${label}: names がありません`);
		return;
	}
	if (!isNonBlankString(item.names.ja)) {
		errors.push(`${label}: 日本語の名前（names.ja）が空です`);
	}
	for (const [locale, name] of Object.entries(item.names)) {
		if (!(MENU_LOCALES as readonly string[]).includes(locale)) {
			errors.push(`${label}: 未知の言語 "${locale}" の名前があります`);
		} else if (!isNonBlankString(name)) {
			errors.push(`${label}: names.${locale} が空です。名前がない言語は項目ごと省いてください`);
		}
	}
}

function validateNumbers(items: MenuItem[], errors: string[]): void {
	const seen = new Map<number, string>();
	for (const item of items) {
		const earlier = seen.get(item.number);
		if (earlier !== undefined) {
			errors.push(`番号 ${item.number} が重複しています（${earlier} と ${item.code}）`);
		} else {
			seen.set(item.number, item.code);
		}
	}
	const missing: number[] = [];
	for (let n = 1; n <= items.length; n++) {
		if (!seen.has(n)) missing.push(n);
	}
	if (missing.length > 0) {
		errors.push(
			`番号が 1 から ${items.length} まで続いていません。欠けている番号: ${missing.join(', ')}`
		);
	}
	for (let i = 1; i < items.length; i++) {
		if (items[i].number < items[i - 1].number) {
			errors.push('items は number の昇順に並べてください');
			break;
		}
	}
}

function validateSampleMixing(data: MenuData, errors: string[]): void {
	for (const item of data.items) {
		const isSampleCode = item.code.startsWith(SAMPLE_CODE_PREFIX);
		if (data.dataset === 'sample' && !isSampleCode) {
			errors.push(
				`見本のデータに本物らしい品 "${item.code}" が混ざっています（見本の code は "${SAMPLE_CODE_PREFIX}" で始めます）`
			);
		}
		if (data.dataset === 'real' && isSampleCode) {
			errors.push(`本物のデータに見本の品 "${item.code}" が混ざっています`);
		}
	}
}

/** 問題の一覧を返す。空なら問題なし。 */
export function validateMenuData(value: unknown): string[] {
	const errors: string[] = [];
	if (!isPlainObject(value)) {
		return ['データがオブジェクトではありません'];
	}
	for (const key of Object.keys(value)) {
		if (!['schemaVersion', 'dataset', 'items'].includes(key)) {
			errors.push(`未知の項目 "${key}" があります`);
		}
	}
	if (value.schemaVersion !== MENU_SCHEMA_VERSION) {
		errors.push(`schemaVersion は ${MENU_SCHEMA_VERSION} にしてください`);
	}
	if (value.dataset !== 'real' && value.dataset !== 'sample') {
		errors.push('dataset は "real" か "sample" にしてください');
	}
	if (!Array.isArray(value.items) || value.items.length === 0) {
		errors.push('items が空です');
		return errors;
	}

	const itemErrors: string[] = [];
	value.items.forEach((item, index) => {
		const code = isPlainObject(item) && typeof item.code === 'string' ? item.code : '';
		validateItem(item, `items[${index}]${code ? ` (${code})` : ''}`, itemErrors);
	});
	errors.push(...itemErrors);
	if (itemErrors.length > 0) {
		return errors;
	}

	const items = value.items as MenuItem[];
	const codes = new Set<string>();
	for (const item of items) {
		if (codes.has(item.code)) {
			errors.push(`code "${item.code}" が重複しています`);
		}
		codes.add(item.code);
	}
	validateNumbers(items, errors);
	if (value.dataset === 'real' || value.dataset === 'sample') {
		validateSampleMixing(value as MenuData, errors);
	}
	return errors;
}

/** 検査を通ったデータだけを返す。問題があれば、すべて並べた例外を投げる。 */
export function parseMenuData(value: unknown): MenuData {
	const errors = validateMenuData(value);
	if (errors.length > 0) {
		throw new Error(`メニューのデータに問題があります:\n- ${errors.join('\n- ')}`);
	}
	return value as MenuData;
}

/**
 * 公開してよいデータかを調べる。見本のままでは公開しない。
 * 問題の一覧を返す。空なら公開してよい。
 */
export function findReleaseProblems(data: MenuData): string[] {
	if (data.dataset !== 'real') {
		return [
			'メニューのデータが見本のままです。本物のデータ（dataset: "real"）に差し替えてください。手順は docs-site/README.md にあります',
		];
	}
	return [];
}

/**
 * JSON が指す絵のファイルと、`static/img/menu/` にあるファイルの食い違いを返す。
 * `directoryFiles` は `static/img/menu/` の中のファイル名の一覧。
 */
export function findImageFileProblems(data: MenuData, directoryFiles: string[]): string[] {
	const errors: string[] = [];
	// 絵ではないファイル（このディレクトリ向けの設定ファイルなど）は対象にしない。
	const files = directoryFiles.filter((file) => IMAGE_FILE_PATTERN.test(file));
	const referenced = new Set(
		data.items.map((item) => item.image.slice(`${MENU_IMAGE_DIR}/`.length))
	);
	for (const item of data.items) {
		if (!files.includes(item.image.slice(`${MENU_IMAGE_DIR}/`.length))) {
			errors.push(`${item.code}: 絵のファイル ${item.image} がありません`);
		}
	}
	for (const file of files) {
		if (!referenced.has(file)) {
			errors.push(
				`static/${MENU_IMAGE_DIR}/${file} はどの品からも使われていません。消してください`
			);
		}
	}
	return errors;
}

/**
 * 公開用のビルドかどうか。GitHub Actions 上で、公開へつながる実行なら true。
 * - main / release への push と、そこから始まる手動実行（サイトの公開）
 * - main / release を base にした pull request（リリースの PR）
 * 手元の公開（`pnpm deploy`）は package.json 側で `--release` を付けて検査する。
 */
export function isReleaseBuild(env: Record<string, string | undefined>): boolean {
	if (env.GITHUB_ACTIONS !== 'true') return false;
	const publishBranches = ['refs/heads/main', 'refs/heads/release'];
	const publishBases = ['main', 'release'];
	if (env.GITHUB_EVENT_NAME === 'workflow_dispatch') return true;
	if (publishBranches.includes(env.GITHUB_REF ?? '')) return true;
	return publishBases.includes(env.GITHUB_BASE_REF ?? '');
}
