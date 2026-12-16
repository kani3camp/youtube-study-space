/**
 * メニューのページ（/menu）が読む `src/data/menu.json` の形と、その検査。
 *
 * このファイルは Node 単体（型除去）でも動くよう、型注釈と `import type` だけを使う。
 *
 * 番号（`number`）は `menu.json` に書かれた値がそのまま正本で、並べ替えも振り直しもしない。
 * 検査するのは、1 以上の整数で重複しないことだけ。抜けた番号があってもよく、
 * `items` は書かれた順に表示する。
 * 品が 0 件のデータも正しい状態で、ページは「準備中」の表示を出す。
 *
 * 絵は PNG か WebP だけを許す。SVG はブラウザで直接開くとスクリプトが動きうるため、
 * 置くこともできない（検査で断る）。
 */

export const MENU_SCHEMA_VERSION = 1;

/** 名前を持てる言語。`ja` は必須で、ほかは手で足す。 */
export const MENU_LOCALES = ['ja', 'en', 'ko', 'zh-Hant'] as const;
export type MenuLocale = (typeof MENU_LOCALES)[number];

export type MenuNames = { ja: string } & Partial<Record<Exclude<MenuLocale, 'ja'>, string>>;

export type MenuItem = {
	/** `!order` に書く番号。 */
	number: number;
	/** 品を見分ける鍵。番号とは別で、見本の品は `sample-` で始める。 */
	code: string;
	names: MenuNames;
	/** サイトのルートからの絵のパス（`img/menu/` の下）。 */
	image: string;
};

/**
 * `real`: 本物のメニュー。
 * `sample`: 試すための見本。公開してはいけない。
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

const IMAGE_PATH_PATTERN = /^img\/menu\/[A-Za-z0-9_-]+\.(png|webp)$/;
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
		errors.push(
			`${label}: image は ${MENU_IMAGE_DIR}/<名前>.png か .webp の形にしてください（SVG は使えません）`
		);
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
	if (!Array.isArray(value.items)) {
		errors.push('items は配列にしてください');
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

export type ImageKind = 'png' | 'webp';

/** 先頭のバイトから、PNG か WebP かを見分ける。どちらでもなければ null。 */
export function detectImageKind(bytes: Uint8Array): ImageKind | null {
	const startsWith = (signature: number[], offset = 0) =>
		bytes.length >= offset + signature.length &&
		signature.every((value, i) => bytes[offset + i] === value);
	if (startsWith([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])) return 'png';
	// "RIFF" ???? "WEBP"
	if (startsWith([0x52, 0x49, 0x46, 0x46]) && startsWith([0x57, 0x45, 0x42, 0x50], 8)) {
		return 'webp';
	}
	return null;
}

/**
 * 公開用のビルドかどうか。公開へつながる GitHub Actions の実行なら true。
 * - サイトを公開するワークフロー（deploy-docs.yml）の実行。手動実行も含む
 * - main / release への push
 * - main / release を base にした pull request（リリースの PR）
 * 検証用に手動で動かした別のワークフローや、dev 向けの実行は対象にしない。
 * 手元の公開（`pnpm deploy`）は、公開用の検査を続けて行う。
 */
export function isReleaseBuild(env: Record<string, string | undefined>): boolean {
	if (env.GITHUB_ACTIONS !== 'true') return false;
	if ((env.GITHUB_WORKFLOW_REF ?? '').includes('/.github/workflows/deploy-docs.yml@')) return true;
	if (['refs/heads/main', 'refs/heads/release'].includes(env.GITHUB_REF ?? '')) return true;
	return ['main', 'release'].includes(env.GITHUB_BASE_REF ?? '');
}
