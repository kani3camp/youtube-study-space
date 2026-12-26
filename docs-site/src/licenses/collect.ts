import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { dirname, join, sep } from 'node:path';

export type PackageLicense = { name: string; version: string; license: string; text: string };

const LICENSE_FILE = /^(licen[cs]e|copying)/i;
const NOTICE_FILE = /^notice/i;
const MIT_START = /permission is hereby granted/i;
const MIT_END = /other\s+dealings\s+in\s+the\s+software/i;

// ファイルが属する npm パッケージのフォルダーを返す。node_modules の外なら null。
// ESM の切り替え用に置かれた、名前や版のない package.json は飛ばす。
export function packageRoot(file: string): string | null {
	for (
		let dir = dirname(file);
		dir.includes(`${sep}node_modules${sep}`) && dir !== dirname(dir);
		dir = dirname(dir)
	) {
		const manifest = join(dir, 'package.json');
		if (!existsSync(manifest)) continue;
		const { name, version } = JSON.parse(readFileSync(manifest, 'utf8'));
		if (name && version) return dir;
	}
	return null;
}

// 条文のファイルを置かず、README の末尾などに全文を載せているパッケージがある。
function textInReadme(root: string): string | undefined {
	const readme = readdirSync(root).find((name) => /^readme/i.test(name));
	if (!readme) return undefined;
	const [, section] = readFileSync(join(root, readme), 'utf8').split(/^#+ *licen[cs]e.*$/im);
	const text = section?.split(/^#+ /m)[0].trim();
	return text && MIT_START.test(text) && MIT_END.test(text) ? text : undefined;
}

// supplements は、条文のファイルを npm に含めていないパッケージの条文（名前@版 → 本文）。版が変わったら確かめ直す。
// 条文が見つからないパッケージがあれば、配布物から黙って抜けないよう例外にする。
export function collectLicenses(
	roots: Iterable<string>,
	supplements: Record<string, string>
): PackageLicense[] {
	const found = new Map<string, PackageLicense>();
	const missing = new Set<string>();
	for (const root of roots) {
		const { name, version, license } = JSON.parse(readFileSync(join(root, 'package.json'), 'utf8'));
		const id = `${name}@${version}`;
		if (found.has(id)) continue;
		const names = readdirSync(root, { withFileTypes: true })
			.filter((entry) => entry.isFile())
			.map((entry) => entry.name)
			.sort();
		const read = (pattern: RegExp) =>
			names
				.filter((file) => pattern.test(file))
				.map((file) => readFileSync(join(root, file), 'utf8').trim())
				.join('\n\n');
		const text = read(LICENSE_FILE) || textInReadme(root) || supplements[id]?.trim();
		if (!text) {
			missing.add(id);
			continue;
		}
		const notice = read(NOTICE_FILE);
		found.set(id, {
			name,
			version,
			license: String(license ?? 'see below'),
			text: notice ? `${text}\n\n${notice}` : text,
		});
	}
	if (missing.size)
		throw new Error(
			`条文が見つからないパッケージがあります。src/licenses/plugin.ts の supplements に足してください: ${[...missing].sort().join(', ')}`
		);
	return [...found.entries()].sort(([a], [b]) => (a < b ? -1 : 1)).map(([, value]) => value);
}

// パッケージの中に、別の作者のコードが含まれることがある。縮小のときに JavaScript から
// 抜き出された著作権表示（*.LICENSE.txt）を、重なりを除いて返す。
export function embeddedNotices(texts: Iterable<string>): string[] {
	const notices = new Set<string>();
	for (const text of texts)
		for (const [comment] of text.matchAll(/\/\*[\s\S]*?\*\/|^\/\/.*$/gm))
			notices.add(comment.trim());
	return [...notices].sort();
}

export function renderLicenses(licenses: PackageLicense[], notices: string[] = []): string {
	const line = '='.repeat(72);
	return `${[
		'This site includes the following third-party software.',
		...licenses.map(
			({ name, version, license, text }) =>
				`${line}\n${name} ${version}\nLicense: ${license}\n${line}\n\n${text}`
		),
		...(notices.length ? [`${line}\nNotices found in the bundled code\n${line}`, ...notices] : []),
	].join('\n\n')}\n`;
}
