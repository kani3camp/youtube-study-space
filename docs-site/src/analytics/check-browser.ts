// ビルドした画面を実際の Chrome で開き、解析の通信と Cookie を確かめる。`pnpm check:analytics` で動く。
//
// Chrome は外の名前を引けないようにして起動し、画面の通信は全部ここで受けて答える。GA4 への送信は
// 記録して 204 を返すだけなので、本物の GA4 には届かない（外から取るのは gtag.js の本体だけ）。
import assert from 'node:assert/strict';
import { type ChildProcess, spawn } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { setTimeout as sleep } from 'node:timers/promises';
import { MEASUREMENT_ID, TAG_URL } from './page-views.ts';

const CHROME = process.env.CHROME_PATH ?? '/usr/bin/google-chrome';
const PARALLEL = 3;
const siteDir = resolve(import.meta.dirname, '../..');
const origin = 'https://kani3camp.github.io';
const base = `${origin}/youtube-study-space`;
const COOKIE = `_ga_${MEASUREMENT_ID.slice(2)}`;
const analyticsHost =
	/(^|\.)(googletagmanager\.com|google-analytics\.com|analytics\.google\.com|doubleclick\.net|googleadservices\.com|googlesyndication\.com)$/;

type Paused = {
	requestId: string;
	request: {
		url: string;
		method: string;
		headers: Record<string, string>;
		postDataEntries?: { bytes?: string }[];
	};
};

const server = createServer();
const port = await new Promise<number>((done) =>
	server.listen(0, '127.0.0.1', () => done((server.address() as { port: number }).port))
);
await new Promise((done) => server.close(done));
const local = `http://127.0.0.1:${port}`;
const serve = spawn(
	process.execPath,
	[
		join(siteDir, 'node_modules/@docusaurus/core/bin/docusaurus.mjs'),
		...['serve', '--no-open', '--host', '127.0.0.1', '--port', String(port)],
	],
	{ cwd: siteDir, stdio: 'ignore' }
);
const gtagSource = Buffer.from(await (await fetch(TAG_URL)).arrayBuffer());

// biome-ignore lint/suspicious/noExplicitAny: DevTools の返事は、命令ごとに形が違う。
type Reply = any;

/** 一時プロファイルの Chrome を1つ動かし、1つのタブを操る。 */
class Tab {
	readonly external: { url: string; body: string; referer: string }[] = [];
	private readonly profile = mkdtempSync(join(tmpdir(), 'docs-analytics-'));
	private readonly netLog = join(this.profile, 'net-log.json');
	private chrome!: ChildProcess;
	private socket!: WebSocket;
	private session?: string;
	private nextId = 0;
	private readonly waiting = new Map<number, (message: Reply) => void>();

	async start(timeZone: string, setup: string) {
		this.chrome = spawn(
			CHROME,
			[
				'--headless=new',
				'--remote-debugging-port=0',
				`--user-data-dir=${this.profile}`,
				`--log-net-log=${this.netLog}`,
				'--host-resolver-rules=MAP * ~NOTFOUND',
				'--no-first-run',
				'--disable-background-networking',
				'--disable-component-update',
				'about:blank',
			],
			{ env: { ...process.env, TZ: timeZone }, stdio: ['ignore', 'ignore', 'pipe'] }
		);
		const url = await new Promise<string>((done, fail) => {
			let log = '';
			this.chrome.stderr?.on('data', (chunk) => {
				log += chunk;
				const found = log.match(/DevTools listening on (\S+)/);
				if (found) done(found[1]);
			});
			this.chrome.once('error', fail);
			this.chrome.once('exit', () => fail(new Error(`Chrome が起動しません\n${log}`)));
		});
		this.socket = new WebSocket(url);
		await new Promise((done) => this.socket.addEventListener('open', done, { once: true }));
		this.socket.addEventListener('message', ({ data }) => {
			const message = JSON.parse(data);
			const settle = this.waiting.get(message.id);
			if (typeof settle === 'function') settle(message);
			else if (message.method === 'Fetch.requestPaused') void this.answer(message.params);
		});
		const { targetInfos } = await this.call('Target.getTargets');
		const { targetId } = targetInfos.find(({ type }: { type: string }) => type === 'page');
		this.session = (
			await this.call('Target.attachToTarget', { targetId, flatten: true })
		).sessionId;
		await this.call('Page.enable');
		await this.call('Fetch.enable');
		await this.call('Page.addScriptToEvaluateOnNewDocument', { source: setup });
	}

	call(method: string, params: object = {}): Promise<Reply> {
		const id = ++this.nextId;
		const reply = new Promise((done, fail) =>
			this.waiting.set(id, ({ result, error }) => {
				this.waiting.delete(id);
				if (error) fail(new Error(`${method}: ${error.message}`));
				else done(result);
			})
		);
		this.socket.send(JSON.stringify({ id, method, params, sessionId: this.session }));
		return reply;
	}

	private async answer({ requestId, request }: Paused) {
		const url = new URL(request.url);
		let status = 204;
		let headers = new Headers({ 'access-control-allow-origin': origin });
		let body = Buffer.alloc(0);
		if (url.origin === origin) {
			// GitHub Pages と同じく、言語のトップは末尾の / を付けたまま配る。
			const response = await fetch(local + url.pathname.replace(/\/$/, ''));
			status = response.status;
			headers = new Headers(response.headers);
			headers.delete('content-encoding');
			headers.delete('content-length');
			body = Buffer.from(await response.arrayBuffer());
		} else {
			const sent = (request.postDataEntries ?? []).map(({ bytes = '' }) => bytes);
			this.external.push({
				url: request.url,
				body: sent.map((bytes) => Buffer.from(bytes, 'base64').toString()).join(''),
				referer: request.headers.Referer ?? '',
			});
			if (url.pathname === '/gtag/js') {
				status = 200;
				headers.set('content-type', 'text/javascript');
				body = gtagSource;
			}
		}
		await this.call('Fetch.fulfillRequest', {
			requestId,
			responseCode: status,
			responseHeaders: [...headers].map(([name, value]) => ({ name, value })),
			body: body.toString('base64'),
		}).catch(() => {}); // 画面を移って取り消された通信には、答えられない。
	}

	async run(expression: string) {
		const { result, exceptionDetails } = await this.call('Runtime.evaluate', {
			expression,
			awaitPromise: true,
			returnByValue: true,
			userGesture: true,
		});
		assert.equal(exceptionDetails, undefined, `${expression}: ${JSON.stringify(exceptionDetails)}`);
		return result.value;
	}

	private async until(expression: string) {
		for (let i = 0; i < 100; i++) {
			if (await this.run(expression).catch(() => false)) return;
			await sleep(100);
		}
		assert.fail(`待っても満たされません: ${expression}`);
	}

	async open(path: string, referrer?: string) {
		await this.run('window.leaving = true');
		await this.call('Page.navigate', { url: base + path, referrer, referrerPolicy: 'unsafeUrl' });
		await this.until(
			`!window.leaving && document.documentElement.dataset.hasHydrated === 'true' && document.readyState === 'complete'`
		);
		await sleep(700);
	}

	/** ページ内のリンクを押して移る。画面全体は読み直されない。 */
	async click(path: string) {
		const href = JSON.stringify(`/youtube-study-space${path}`);
		await this.run(`window.sameDocument = true;
			[...document.querySelectorAll('a')].find((a) => a.getAttribute('href') === ${href}).click()`);
		await this.until(`location.pathname + location.hash === ${href}`);
		await sleep(700);
		assert.equal(await this.run('window.sameDocument'), true, `${path}: 画面が読み直された`);
	}

	async cookies(): Promise<string[]> {
		const { cookies } = await this.call('Network.getCookies', { urls: [`${base}/`] });
		return cookies.map(({ name }: { name: string }) => name).sort();
	}

	async close() {
		const exited = new Promise((done) => this.chrome.once('exit', done));
		this.session = undefined;
		await this.call('Browser.close').catch(() => {});
		await exited;
		// ここで受けられなかった通信や、先につなぐだけの指示も、名前を引こうとした記録に残る。
		const hosts = [
			...readFileSync(this.netLog, 'utf8').matchAll(/"host":"(?:https?:\/\/)?([^":/]+)/g),
		];
		rmSync(this.profile, { recursive: true, force: true, maxRetries: 5 });
		return [...new Set(hosts.map((match) => match[1]))].filter((host) => analyticsHost.test(host));
	}

	/** GA4 へ送ろうとした記録。1回の送信に複数の記録が入ることがある。 */
	events() {
		return this.external
			.filter(({ url }) => new URL(url).pathname.endsWith('/g/collect'))
			.flatMap(({ url, body }) =>
				(body || '\n')
					.split(/\r?\n/)
					.filter((line, i) => line || i === 0)
					.map((line) => {
						const all = new URLSearchParams(line);
						for (const [key, value] of new URL(url).searchParams)
							if (!all.has(key)) all.set(key, value);
						return all;
					})
			);
	}
}

type Scenario = {
	name: string;
	timeZone: string;
	setup?: string;
	check: (tab: Tab) => Promise<void>;
};

const GPC = `Object.defineProperty(navigator, 'globalPrivacyControl', { value: true, configurable: true });`;

const refused = (name: string, timeZone: string, setup = ''): Scenario => ({
	name: `動かさない: ${name}`,
	timeZone,
	setup,
	async check(tab) {
		await tab.open('/');
		for (const cookie of ['_ga', COOKIE])
			await tab.run(`document.cookie = '${cookie}=x; Path=/; Domain=kani3camp.github.io'`);
		await tab.open('/docs/essential');
		assert.deepEqual(await tab.cookies(), ['_ga'], 'このサイトの Cookie だけを消す');
		await tab.run(`document.cookie = '_ga=; Path=/; Domain=kani3camp.github.io; Max-Age=0'`);
		await tab.click('/docs/basic');
		await tab.click('/about-analytics');
		for (const path of ['/docs/advanced', '/en/about-analytics', '/no-such-page'])
			await tab.open(path);
		await sleep(1000);
		assert.deepEqual(tab.external, [], '外への通信がある');
		assert.deepEqual(await tab.cookies(), []);
	},
});

const allowed = (timeZone: string, locale: string): Scenario => ({
	name: `動かす: ${timeZone}`,
	timeZone,
	async check(tab) {
		await tab.open(`${locale}/no-such-page?q=secret`);
		assert.deepEqual(tab.external, [], '404 で外への通信がある');

		const home = `${locale}/`;
		await tab.open(
			`${home}?q=secret&utm_source=secret&gclid=secret#secret`,
			'https://example.com/?q=secret'
		);
		assert.match(await tab.run('document.referrer'), /^https:\/\/example\.com\//);
		await tab.click(`${locale}/docs/essential`);
		// 拡張計測が見る操作: 見出しへの移動、下までのスクロール、外部リンク。
		await tab.run(`document.querySelector('a.hash-link').click()`);
		await tab.run('window.scrollTo(0, document.body.scrollHeight)');
		await tab.run(`addEventListener('click', (event) => event.preventDefault());
			document.querySelector('a[href*="github.com"]').click()`);
		await sleep(1500);
		await tab.click(`${locale}/about-analytics`);
		await tab.open(`${locale}/docs/basic?q=secret`);
		await tab.run(`history.pushState({}, '', '?q=secret')`);
		await sleep(500);
		await tab.click(home);
		await sleep(1500);
		await tab.open('/no-such-page?q=secret');

		const views = tab.events().map((event) => ({
			name: event.get('en'),
			url: event.get('dl'),
			title: event.get('dt'),
			referrer: event.get('dr') ?? '',
			consent: event.get('gcs'),
		}));
		assert.deepEqual(
			views.map(({ name, url }) => [name, url]),
			[
				home,
				`${locale}/docs/essential`,
				`${locale}/about-analytics`,
				`${locale}/docs/basic`,
				home,
			].map((path) => ['page_view', base + path])
		);
		for (const { title, referrer, consent } of views)
			assert.deepEqual([Boolean(title), referrer, consent], [true, '', 'G101']);
		assert.equal(new Set(views.map(({ title }) => title)).size, 4, '題名が前のページのまま');
		for (const { url, body, referer } of tab.external) {
			const { hostname, pathname } = new URL(url);
			assert.ok(
				pathname === '/gtag/js' ||
					/(^|\.)(google-analytics|analytics\.google)\.com$/.test(hostname),
				`解析のほかの通信: ${url}`
			);
			assert.ok(['', `${origin}/`].includes(referer), `参照元のヘッダー: ${referer}`);
			assert.doesNotMatch(`${url}\n${body}`, /secret|example\.com|no-such-page/);
		}
		assert.deepEqual(await tab.cookies(), ['_ga', COOKIE]);
		console.log(
			`  ${timeZone}\n${views.map(({ url, title }) => `    ${url} ${title}`).join('\n')}`
		);
	},
});

const scenarios: Scenario[] = [
	...['Europe/Paris', 'Europe/London', 'America/Toronto', 'UTC'].map((zone) => refused(zone, zone)),
	refused(
		'知らない時間帯',
		'Asia/Tokyo',
		`Intl.DateTimeFormat.prototype.resolvedOptions = () => ({ timeZone: 'Asia/Nowhere' });`
	),
	refused('Asia/Tokyo で Global Privacy Control がオン', 'Asia/Tokyo', GPC),
	allowed('Asia/Tokyo', ''),
	allowed('Asia/Seoul', '/ko'),
	allowed('Asia/Taipei', '/zh-Hant'),
	allowed('America/New_York', '/en'),
	{
		name: '見ている途中で Global Privacy Control をオンにしたら、その後は送らない',
		timeZone: 'Asia/Tokyo',
		async check(tab) {
			await tab.open('/');
			await sleep(1500);
			assert.equal(tab.events().length, 1);
			await tab.run(`${GPC} dispatchEvent(new Event('pageshow'))`);
			await tab.click('/docs/essential');
			await sleep(1500);
			assert.equal(tab.events().length, 1);
			assert.ok(!(await tab.cookies()).includes(COOKIE));
		},
	},
	{
		name: 'オプトアウト アドオンの設定があれば、送らない',
		timeZone: 'Asia/Tokyo',
		setup: 'window._gaUserPrefs = { ioo: () => true };',
		async check(tab) {
			await tab.open('/');
			await tab.click('/docs/essential');
			await sleep(1500);
			assert.deepEqual(tab.events(), []);
		},
	},
];

let failures = 0;
try {
	for (let i = 0; ; i++) {
		if (
			await fetch(`${local}/youtube-study-space/`).then(
				({ ok }) => ok,
				() => false
			)
		)
			break;
		assert.ok(i < 100, 'ビルドした画面を配れません。先に pnpm build を動かしてください');
		await sleep(100);
	}
	const only = (process.argv[2] as string | undefined) ?? '';
	const queue = scenarios.filter(({ name }) => name.includes(only));
	assert.ok(queue.length > 0, `合う確かめがありません: ${only}`);
	const worker = async () => {
		for (let scenario = queue.shift(); scenario; scenario = queue.shift()) {
			const tab = new Tab();
			const errors: unknown[] = [];
			await tab
				.start(scenario.timeZone, scenario.setup ?? '')
				.then(() => scenario.check(tab))
				.catch((error) => errors.push(error));
			const leaked = await tab.close();
			if (leaked.length > 0) errors.push(new Error(`受けられなかった通信: ${leaked}`));
			console.log(`${errors.length === 0 ? '✔' : '✖'} ${scenario.name}`);
			for (const error of errors) console.error(error);
			failures += errors.length === 0 ? 0 : 1;
		}
	};
	await Promise.all(Array.from({ length: PARALLEL }, worker));
} finally {
	serve.kill();
}
assert.equal(failures, 0, `${failures}件が合いません`);
