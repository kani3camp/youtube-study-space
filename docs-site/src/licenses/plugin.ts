import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import type { Plugin } from '@docusaurus/types';
import { collectLicenses, packageRoot, renderLicenses } from './collect';

// webpack は直接の依存ではないので、型は Docusaurus の型からたどる。
type WebpackConfig = Parameters<NonNullable<Plugin['configureWebpack']>>[0];
type WebpackPlugin = Exclude<
	NonNullable<WebpackConfig['plugins']>[number],
	((...args: never[]) => unknown) | string | number | boolean | null | undefined
>;
type Compiler = Parameters<WebpackPlugin['apply']>[0];
type Compilation = Parameters<Parameters<Compiler['hooks']['thisCompilation']['tap']>[1]>[0];
type Module = Compilation['modules'] extends Set<infer M> ? M : never;

const NAME = 'third-party-licenses';

// ブラウザへ配る JavaScript と CSS に入ったパッケージの条文を、third-party-licenses.txt にまとめて出す。
class ThirdPartyLicensesPlugin {
	private readonly siteDir: string;
	constructor(siteDir: string) {
		this.siteDir = siteDir;
	}

	apply(compiler: Compiler) {
		const { Compilation, sources } = compiler.webpack;
		compiler.hooks.thisCompilation.tap(NAME, (compilation) => {
			compilation.hooks.processAssets.tap(
				{ name: NAME, stage: Compilation.PROCESS_ASSETS_STAGE_ADDITIONS },
				() => {
					// webpack の実行時の処理も、出力の JavaScript に入る。
					const roots = new Set([dirname(require.resolve('webpack/package.json'))]);
					const visit = (module: Module) => {
						// まとめられたモジュールは、中の1つずつを見る。
						for (const inner of (module as { modules?: Module[] }).modules ?? []) visit(inner);
						const file = module.nameForCondition();
						const root = file && packageRoot(file);
						if (root) roots.add(root);
					};
					for (const module of compilation.modules)
						if (compilation.chunkGraph.getNumberOfModuleChunks(module) > 0) visit(module);
					const licenses = collectLicenses(roots, {
						infima: readFileSync(join(this.siteDir, 'src/licenses/infima.LICENSE.txt'), 'utf8'),
					});
					compilation.emitAsset(
						'third-party-licenses.txt',
						new sources.RawSource(renderLicenses(licenses))
					);
				}
			);
		});
	}
}

export default function thirdPartyLicenses({ siteDir }: { siteDir: string }): Plugin {
	return {
		name: NAME,
		configureWebpack: (_config, isServer) =>
			isServer || process.env.NODE_ENV !== 'production'
				? {}
				: { plugins: [new ThirdPartyLicensesPlugin(siteDir)] },
	};
}
