// 「画面の見方」と README の画面写真を、Storybook の「ドキュメント用の画面写真」から撮り直す。
// 使い方は docs-site/README.md の「画面写真の更新」を参照する。
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { parseArgs } from 'node:util';

const { values } = parseArgs({
	options: {
		storybook: { type: 'string', default: 'http://127.0.0.1:6006' },
		out: { type: 'string', default: path.join(import.meta.dirname, '../static/img') },
		format: { type: 'string', default: 'webp' },
	},
});

/**
 * clip は配信画面（1920 × 1080）の中の撮る範囲 [x, y, 幅, 高さ]。
 * scale は書き出しの倍率で、文字を読ませる写真は 2 にする。
 */
const SHOTS = [
	{ name: 'screen-guide-overview', story: 'overview', clip: [0, 0, 1920, 1080], scale: 0.75 },
	{
		name: 'screen-guide-seats-general',
		story: 'general-seats',
		clip: [590, 350, 500, 430],
		scale: 2,
	},
	{
		name: 'screen-guide-seats-badges',
		story: 'general-seats-badges',
		clip: [240, 500, 400, 380],
		scale: 2,
	},
	{
		name: 'screen-guide-seats-member',
		story: 'member-seats',
		clip: [40, 285, 640, 250],
		scale: 1.5,
	},
	{ name: 'screen-guide-sidebar-top', story: 'sidebar', clip: [1490, 0, 430, 575], scale: 1.5 },
	{
		name: 'screen-guide-sidebar-bottom',
		story: 'sidebar',
		clip: [1490, 575, 430, 505],
		scale: 1.5,
	},
	{ name: 'screen-guide-bottom-people', story: 'bottom-bar', clip: [0, 965, 720, 115], scale: 2 },
	{ name: 'screen-guide-bottom-trend', story: 'plain', clip: [760, 965, 580, 115], scale: 2 },
	{ name: 'readme-hero', story: 'plain', clip: [0, 0, 1920, 1080], scale: 0.625 },
];

/** 画面に必ず写る画像。ひとつでも読み込めなければ、欠けた写真を書き出さずに終わる。 */
const REQUIRED_IMAGE_ALTS = ['room image', 'background image'];

const STORY_PREFIX = encodeURIComponent('ドキュメント用の画面写真');
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

const storybookUrl = new URL(values.storybook);
if (!['http:', 'https:'].includes(storybookUrl.protocol)) {
	throw new Error('--storybook には http(s) の URL を指定してください。');
}

const profileDir = fs.mkdtempSync(path.join(os.tmpdir(), 'screen-guide-'));
const chrome = spawn(
	process.env.CHROME_BIN ?? 'google-chrome',
	[
		'--headless=new',
		'--remote-debugging-port=0',
		`--user-data-dir=${profileDir}`,
		'--no-first-run',
		'--hide-scrollbars',
		'--force-color-profile=srgb',
		'about:blank',
	],
	{ stdio: 'ignore' }
);

/** 自分が起動した Chrome の、ローカルのデバッグ用 WebSocket にだけ接続する。 */
const connectToChrome = async () => {
	for (let attempt = 0; attempt < 100; attempt++) {
		try {
			const port = Number(
				fs.readFileSync(path.join(profileDir, 'DevToolsActivePort'), 'utf8').split('\n')[0]
			);
			if (Number.isInteger(port) && port > 0 && port < 65536) {
				const targets = await (await fetch(`http://127.0.0.1:${port}/json`)).json();
				const page = targets.find((target) => target.type === 'page');
				const debuggerUrl = page && new URL(page.webSocketDebuggerUrl);
				if (
					debuggerUrl?.protocol === 'ws:' &&
					debuggerUrl.hostname === '127.0.0.1' &&
					Number(debuggerUrl.port) === port
				) {
					return new WebSocket(debuggerUrl);
				}
			}
		} catch {
			// Chrome の起動を待つ。
		}
		await sleep(200);
	}
	throw new Error('Chrome に接続できませんでした。');
};

const socket = await connectToChrome();
await new Promise((resolve) => {
	socket.onopen = resolve;
});
let lastId = 0;
/** 応答を待っているリクエスト。キーは自分が振った整数の ID。 */
const waiting = new Map();
socket.onmessage = ({ data }) => {
	const message = JSON.parse(data);
	if (!Number.isInteger(message.id)) return;
	const request = waiting.get(message.id);
	if (request === undefined) return;
	waiting.delete(message.id);
	if (message.error) {
		request.reject(new Error(message.error.message));
	} else {
		request.resolve(message.result);
	}
};
const send = (method, params = {}) =>
	new Promise((resolve, reject) => {
		const id = ++lastId;
		waiting.set(id, { resolve, reject });
		socket.send(JSON.stringify({ id, method, params }));
	});

const evaluate = async (expression) => {
	const { result, exceptionDetails } = await send('Runtime.evaluate', {
		expression,
		returnByValue: true,
	});
	if (exceptionDetails) throw new Error(`ページ内の確認に失敗しました: ${exceptionDetails.text}`);
	return result.value;
};

/** ストーリーが描画され、必要な画像がすべて読み込まれるまで待つ。 */
const waitUntilReady = async (story) => {
	const check = `(() => {
		if (document.body.classList.contains('sb-show-errordisplay')) return 'ストーリーの描画でエラーが出ています。'
		// 表示していない部屋の画像は写らないので、見えている画像だけを確かめる。
		const images = [...document.images].filter((image) => image.getClientRects().length > 0)
		for (const alt of ${JSON.stringify(REQUIRED_IMAGE_ALTS)}) {
			const image = images.find((candidate) => candidate.alt === alt)
			if (!image) return '「' + alt + '」の画像が見つかりません。'
			if (!image.complete) return '「' + alt + '」の画像を読み込み中です。'
			if (image.naturalWidth === 0) return '「' + alt + '」の画像を読み込めませんでした（' + image.currentSrc + '）。'
		}
		const broken = images.find((image) => image.complete && image.naturalWidth === 0)
		if (broken) return '読み込めない画像があります（' + broken.currentSrc + '）。'
		if (document.fonts.status !== 'loaded') return 'フォントを読み込み中です。'
		return ''
	})()`;
	let problem = '';
	for (let attempt = 0; attempt < 60; attempt++) {
		problem = await evaluate(check);
		if (problem === '') return;
		if (problem.startsWith('ストーリーの描画で')) break;
		await sleep(500);
	}
	throw new Error(
		`ストーリー「${story}」を撮影できません。${problem}\n部屋と背景の画像を youtube-monitor/public/images/ に置いたか確かめてください（docs-site/README.md を参照）。`
	);
};

try {
	await send('Emulation.setDeviceMetricsOverride', {
		width: 1920,
		height: 1080,
		deviceScaleFactor: 1,
		mobile: false,
	});
	// すべて撮れてから書き出す。途中で失敗したときに、古い写真と新しい写真が混ざらないようにする。
	const captured = [];
	for (const story of new Set(SHOTS.map((shot) => shot.story))) {
		await send('Page.navigate', {
			url: new URL(`/iframe.html?id=${STORY_PREFIX}--${story}&viewMode=story`, storybookUrl).href,
		});
		await sleep(1000);
		await waitUntilReady(story);
		// 席や時計の色が変わり終えるのを待つ。
		await sleep(7000);
		for (const shot of SHOTS.filter((candidate) => candidate.story === story)) {
			const [x, y, width, height] = shot.clip;
			const { data } = await send('Page.captureScreenshot', {
				format: values.format,
				quality: 82,
				clip: { x, y, width, height, scale: shot.scale },
			});
			captured.push({ file: path.join(values.out, `${shot.name}.${values.format}`), data });
		}
	}
	fs.mkdirSync(values.out, { recursive: true });
	for (const { file, data } of captured) {
		fs.writeFileSync(file, Buffer.from(data, 'base64'));
		console.log(file);
	}
} finally {
	socket.close();
	chrome.kill();
	await sleep(500);
	fs.rmSync(profileDir, { recursive: true, force: true, maxRetries: 5 });
}
