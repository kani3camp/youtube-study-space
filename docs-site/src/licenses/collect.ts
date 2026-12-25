import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { dirname, join, sep } from 'node:path';

export type PackageLicense = { name: string; version: string; license: string; text: string };

const TEXT_FILE = /^(licen[cs]e|copying|notice)/i;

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
	return text && /permission is hereby granted/i.test(text) ? text : undefined;
}

// supplements は、条文のファイルを npm に含めていないパッケージの条文（名前 → 本文）。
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
		const files = readdirSync(root, { withFileTypes: true })
			.filter((entry) => entry.isFile() && TEXT_FILE.test(entry.name))
			.map((entry) => entry.name)
			.sort();
		const text = files.length
			? files.map((file) => readFileSync(join(root, file), 'utf8').trim()).join('\n\n')
			: (textInReadme(root) ?? supplements[name]?.trim());
		if (!text) {
			missing.add(id);
			continue;
		}
		found.set(id, { name, version, license: String(license ?? 'see below'), text });
	}
	if (missing.size)
		throw new Error(
			`条文が見つからないパッケージがあります。src/licenses/plugin.ts の supplements に足してください: ${[...missing].sort().join(', ')}`
		);
	return [...found.entries()].sort(([a], [b]) => (a < b ? -1 : 1)).map(([, value]) => value);
}

export function renderLicenses(licenses: PackageLicense[]): string {
	const line = '='.repeat(72);
	return `${[
		'This site includes the following third-party software.',
		...licenses.map(
			({ name, version, license, text }) =>
				`${line}\n${name} ${version}\nLicense: ${license}\n${line}\n\n${text}`
		),
	].join('\n\n')}\n`;
}
