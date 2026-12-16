import * as fs from 'node:fs'
import * as path from 'node:path'

export const MAX_IMAGE_BYTES = 1024 * 1024
const DOWNLOAD_TIMEOUT_MS = 30000

export type ImageExtension = 'svg' | 'png' | 'webp' | 'jpg'

export type ImageAsset = {
	extension: ImageExtension
	bytes: Uint8Array
}

const CONTENT_TYPE_EXTENSIONS: Record<string, ImageExtension> = {
	'image/svg+xml': 'svg',
	'image/png': 'png',
	'image/webp': 'webp',
	'image/jpeg': 'jpg',
}

export const MIME_BY_EXTENSION: Record<ImageExtension, string> = {
	svg: 'image/svg+xml',
	png: 'image/png',
	webp: 'image/webp',
	jpg: 'image/jpeg',
}

function extensionFromPath(pathname: string): ImageExtension | null {
	const match = /\.(svg|png|webp|jpe?g)$/i.exec(pathname)
	if (!match) return null
	const ext = match[1].toLowerCase()
	return ext === 'jpeg' ? 'jpg' : (ext as ImageExtension)
}

/** ContentTypeを優先し、分からなければURLの拡張子で決める */
export function detectExtension(
	contentType: string | null,
	pathname: string,
): ImageExtension | null {
	const type = contentType?.split(';')[0].trim().toLowerCase() ?? ''
	return CONTENT_TYPE_EXTENSIONS[type] ?? extensionFromPath(pathname)
}

const startsWith = (bytes: Uint8Array, signature: number[], offset = 0) =>
	signature.every((value, i) => bytes[offset + i] === value)

/**
 * SVGの先頭にあるXML宣言・DOCTYPE・コメント・空白を読み飛ばす。
 * 入れ子の繰り返しを持つ正規表現は、入力次第で極端に遅くなるため使わない。
 */
function skipSvgPrologue(text: string): string {
	let rest = text.trimStart()
	for (;;) {
		let end = -1
		if (rest.startsWith('<?')) end = rest.indexOf('?>') + 2
		else if (rest.startsWith('<!--')) end = rest.indexOf('-->') + 3
		else if (/^<!doctype/i.test(rest)) end = rest.indexOf('>') + 1
		else return rest
		if (end < 3) return rest
		rest = rest.slice(end).trimStart()
	}
}

/**
 * サイトへ置く前に、絵として妥当かを確かめる。
 * SVGはサイトと同じ出所から配信され、直接開かれるとスクリプトが動くため、
 * スクリプトや外部への参照を含むものは取り込まない。
 */
export function assertValidImage(
	extension: ImageExtension,
	bytes: Uint8Array,
	label: string,
): void {
	if (bytes.length === 0) {
		throw new Error(`${label}: 絵のファイルが空です`)
	}
	if (bytes.length > MAX_IMAGE_BYTES) {
		throw new Error(
			`${label}: 絵のファイルが大きすぎます (${bytes.length} バイト。上限 ${MAX_IMAGE_BYTES})`,
		)
	}
	switch (extension) {
		case 'svg': {
			const text = new TextDecoder('utf-8').decode(bytes)
			if (!/^<svg[\s>]/i.test(skipSvgPrologue(text))) {
				throw new Error(`${label}: SVGとして読めません`)
			}
			if (
				/<script|<foreignObject|<iframe|\son[a-z]+\s*=|javascript:|data:text\/html/i.test(
					text,
				)
			) {
				throw new Error(
					`${label}: SVGにスクリプトなどの危険な記述が含まれています`,
				)
			}
			return
		}
		case 'png':
			if (!startsWith(bytes, [0x89, 0x50, 0x4e, 0x47])) {
				throw new Error(`${label}: PNGとして読めません`)
			}
			return
		case 'jpg':
			if (!startsWith(bytes, [0xff, 0xd8, 0xff])) {
				throw new Error(`${label}: JPEGとして読めません`)
			}
			return
		case 'webp':
			if (
				!startsWith(bytes, [0x52, 0x49, 0x46, 0x46]) ||
				!startsWith(bytes, [0x57, 0x45, 0x42, 0x50], 8)
			) {
				throw new Error(`${label}: WebPとして読めません`)
			}
			return
	}
}

/** URLから絵を取り込む。URLそのものはサイトのデータへ書かない。 */
export async function downloadImage(
	url: string,
	label: string,
	fetchImpl: typeof fetch = fetch,
): Promise<ImageAsset> {
	const response = await fetchImpl(url, {
		signal: AbortSignal.timeout(DOWNLOAD_TIMEOUT_MS),
	})
	if (!response.ok) {
		throw new Error(
			`${label}: 絵を取得できませんでした (HTTP ${response.status})`,
		)
	}
	const extension = detectExtension(
		response.headers.get('content-type'),
		new URL(url).pathname,
	)
	if (!extension) {
		throw new Error(`${label}: 絵の種類が分かりません（SVG/PNG/WebP/JPEGのみ）`)
	}
	const bytes = new Uint8Array(await response.arrayBuffer())
	assertValidImage(extension, bytes, label)
	return { extension, bytes }
}

/** 手元のファイルから絵を読む（見本用） */
export function readImageFile(filePath: string, label: string): ImageAsset {
	const extension = extensionFromPath(filePath)
	if (!extension) {
		throw new Error(
			`${label}: 絵の種類が分かりません: ${path.basename(filePath)}`,
		)
	}
	const bytes = new Uint8Array(fs.readFileSync(filePath))
	assertValidImage(extension, bytes, label)
	return { extension, bytes }
}

/** メニュー表画像のHTMLへ埋め込むためのdata URI */
export function toDataUri(
	extension: ImageExtension,
	bytes: Uint8Array,
): string {
	return `data:${MIME_BY_EXTENSION[extension]};base64,${Buffer.from(bytes).toString('base64')}`
}
