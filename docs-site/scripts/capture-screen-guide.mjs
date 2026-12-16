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
		only: { type: 'string' },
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
	{ name: 'screen-guide-sidebar', story: 'sidebar', clip: [1490, 0, 430, 1080], scale: 1.5 },
	{ name: 'screen-guide-bottom-people', story: 'bottom-bar', clip: [0, 965, 720, 115], scale: 2 },
	{ name: 'screen-guide-bottom-trend', story: 'bottom-bar', clip: [760, 965, 580, 115], scale: 2 },
	{ name: 'readme-hero', story: 'plain', clip: [0, 0, 1920, 1080], scale: 0.625 },
];

const STORY_PREFIX = encodeURIComponent('ドキュメント用の画面写真');
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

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

const readDebuggerUrl = async () => {
	for (let attempt = 0; attempt < 100; attempt++) {
		try {
			const [port] = fs
				.readFileSync(path.join(profileDir, 'DevToolsActivePort'), 'utf8')
				.split('\n');
			const targets = await (await fetch(`http://127.0.0.1:${port}/json`)).json();
			const page = targets.find((target) => target.type === 'page');
			if (page) return page.webSocketDebuggerUrl;
		} catch {
			// Chrome の起動を待つ。
		}
		await sleep(200);
	}
	throw new Error('Chrome に接続できませんでした。');
};

const socket = new WebSocket(await readDebuggerUrl());
await new Promise((resolve) => {
	socket.onopen = resolve;
});
let lastId = 0;
const waiting = new Map();
socket.onmessage = ({ data }) => {
	const message = JSON.parse(data);
	waiting.get(message.id)?.(message);
};
const send = (method, params = {}) =>
	new Promise((resolve, reject) => {
		const id = ++lastId;
		waiting.set(id, (message) =>
			message.error ? reject(new Error(message.error.message)) : resolve(message.result)
		);
		socket.send(JSON.stringify({ id, method, params }));
	});

try {
	await send('Emulation.setDeviceMetricsOverride', {
		width: 1920,
		height: 1080,
		deviceScaleFactor: 1,
		mobile: false,
	});
	fs.mkdirSync(values.out, { recursive: true });
	const stories = [...new Set(SHOTS.map(({ story }) => story))];
	for (const story of stories) {
		const url = `${values.storybook}/iframe.html?id=${STORY_PREFIX}--${story}&viewMode=story`;
		await send('Page.navigate', { url });
		// 画像・フォントの読み込みと、30秒かけて変わる色の切り替えが終わるのを待つ。
		await sleep(8000);
		for (const shot of SHOTS.filter((candidate) => candidate.story === story)) {
			if (values.only && values.only !== shot.name) continue;
			const [x, y, width, height] = shot.clip;
			const { data } = await send('Page.captureScreenshot', {
				format: values.format,
				quality: 82,
				clip: { x, y, width, height, scale: shot.scale },
			});
			const file = path.join(values.out, `${shot.name}.${values.format}`);
			fs.writeFileSync(file, Buffer.from(data, 'base64'));
			console.log(file);
		}
	}
} finally {
	socket.close();
	chrome.kill();
	await sleep(500);
	fs.rmSync(profileDir, { recursive: true, force: true, maxRetries: 5 });
}
