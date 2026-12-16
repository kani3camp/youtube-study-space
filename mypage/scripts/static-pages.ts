import { statSync } from 'node:fs'
import { readFile, writeFile } from 'node:fs/promises'
import { resolve, sep } from 'node:path'
import { createServer, type Plugin, type ResolvedConfig } from 'vite'
import { appShellFilename } from '../src/hosting.ts'
import { homeServiceName, staticHomeID } from '../src/static-home-marker.ts'

const emptyRoot = '<div id="root"></div>'
const templateTitle = '<title>オンライン作業部屋 マイページ</title>'

type StaticPages = {
	renderStaticHome: () => string
	renderStaticPolicies: () => {
		filename: string
		title: string
		body: string
	}[]
}

// 静的トップを含まないアプリ本体のHTMLに、ページ固有の本文と題名を差し込む。
export function withStaticBody(
	template: string,
	body: string,
	title = templateTitle,
) {
	return template
		.replace(emptyRoot, () => `<div id="root">${body}</div>`)
		.replace(templateTitle, () => title)
}

// `vite preview`でHostingと同じ振り分けにするための書き換え先。
// Viteの既定のフォールバックはindex.html（静的なトップ）なので、
// ほかの経路でトップの本文が一瞬でも見えないよう、アプリ本体のHTMLへ向ける。
// Hostingと同じく、出力に実在するファイルだけをそのまま返し、実在しない経路は
// 拡張子の有無にかかわらず（/unknown.txt も）アプリ本体のHTMLにする。
export function previewRewrite(
	url: string,
	exists: (pathname: string) => boolean,
) {
	const split = url.indexOf('?')
	const pathname = split < 0 ? url : url.slice(0, split)
	const query = split < 0 ? '' : url.slice(split)
	const target = (() => {
		if (pathname === '/') return pathname
		if (/^\/(privacy|terms)\/?$/.test(pathname))
			return `/${pathname.replaceAll('/', '')}.html`
		return exists(pathname) ? pathname : `/${appShellFilename}`
	})()
	return target + query
}

function fileExistsIn(outDir: string) {
	return (pathname: string) => {
		try {
			const file = resolve(outDir, `.${decodeURIComponent(pathname)}`)
			return file.startsWith(outDir + sep) && statSync(file).isFile()
		} catch {
			return false
		}
	}
}

export function staticPages(): Plugin {
	let config: ResolvedConfig

	return {
		name: 'mypage-static-pages',
		configResolved(resolved) {
			config = resolved
		},
		configurePreviewServer(server) {
			const { root, build } = server.config
			const exists = fileExistsIn(resolve(root, build.outDir))
			server.middlewares.use((req, _res, next) => {
				if (req.url) req.url = previewRewrite(req.url, exists)
				next()
			})
		},
		async writeBundle() {
			const { root, mode, envDir, build } = config
			const outDir = resolve(root, build.outDir)
			const template = await readFile(resolve(outDir, 'index.html'), 'utf8')
			if (!template.includes(emptyRoot) || !template.includes(templateTitle))
				throw new Error(
					'Static page HTML template is missing its root or title',
				)

			const server = await createServer({
				configFile: false,
				root,
				mode,
				envDir,
				appType: 'custom',
				server: { middlewareMode: true, watch: null, ws: false },
				optimizeDeps: { noDiscovery: true, include: [] },
			})
			try {
				const { renderStaticHome, renderStaticPolicies } =
					(await server.ssrLoadModule('/src/static-pages.tsx')) as StaticPages
				for (const { filename, title, body } of renderStaticPolicies()) {
					await writeFile(
						resolve(outDir, filename),
						withStaticBody(
							template,
							body,
							`<title>${title} | オンライン作業部屋</title>`,
						),
					)
				}
				// 本文を持たない元のHTMLをapp.htmlへ退避してから、index.htmlを静的なトップに置き換える。
				await writeFile(resolve(outDir, appShellFilename), template)
				await writeFile(
					resolve(outDir, 'index.html'),
					template
						.replace(
							emptyRoot,
							() =>
								`<div id="${staticHomeID}">${renderStaticHome()}</div>${emptyRoot}`,
						)
						.replace(templateTitle, () => `<title>${homeServiceName}</title>`),
				)
			} finally {
				await server.close()
			}
		},
	}
}
