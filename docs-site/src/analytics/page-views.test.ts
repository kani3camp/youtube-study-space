import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
	type AnalyticsWindow,
	createPageViews,
	MEASUREMENT_ID,
	publishedPaths,
} from './page-views.ts';
import { deniedRegions } from './region.ts';

const origin = 'https://example.test';
const disabledKey = `ga-disable-${MEASUREMENT_ID}` as const;

type Script = {
	src: string;
	onerror: () => void;
	remove: () => void;
};

/**
 * ブラウザと gtag.js の代わり。描画待ちは `paint()`、時間切れは `expire()`、部品の用意ができるのは
 * `load()` を呼ぶまで進まない。`open()` はページを開き、描画まで済ませる。
 */
function browser({ allowed = true, prerendering = false } = {}) {
	const listeners: Record<string, () => void> = {};
	const listen = (type: string, listener: () => void) => {
		listeners[type] = listener;
	};
	const scripts: Script[] = [];
	const cookies: string[] = [];
	let frames: (() => void)[] = [];
	let expire = () => {};
	const doc = {
		title: '',
		prerendering,
		addEventListener: listen,
		createElement: () => ({ remove() {} }),
		head: { append: (script: Script) => scripts.push(script) },
		set cookie(value: string) {
			cookies.push(value);
		},
	};
	const win = {
		document: doc,
		location: { origin, hostname: 'example.test' },
		addEventListener: listen,
		requestAnimationFrame: (callback: () => void) => frames.push(callback),
		setTimeout: (callback: () => void, delay?: number) => {
			if (delay) expire = callback;
			else callback();
			return 1;
		},
		clearTimeout: () => {
			expire = () => {};
		},
	} as unknown as AnalyticsWindow;
	const state = { allowed };
	const { view } = createPageViews(win, {
		origin,
		paths: new Set(['/', '/docs/a', '/docs/b']),
		allowed: () => state.allowed,
	});
	const paint = () => {
		const current = frames;
		frames = [];
		for (const frame of current) frame();
	};
	const layer = () => win.ossAnalyticsLayer ?? [];
	const commands = () =>
		layer()
			.filter((command) => typeof command !== 'function')
			.map((command) => [...(command as Iterable<unknown>)]);
	const load = () => {
		for (const command of [...layer()]) if (typeof command === 'function') command();
	};
	return {
		win,
		doc,
		state,
		scripts,
		cookies,
		paint,
		commands,
		load,
		view,
		emit: (type: string) => listeners[type]?.(),
		expire: () => expire(),
		open(path: string, title = path) {
			doc.title = title;
			view(path);
			paint();
		},
		sent: () =>
			commands()
				.filter(([name]) => name === 'event')
				.map(([, , params]) => (params as { page_location: string }).page_location),
	};
}

describe('ページを見た記録', () => {
	it('断る国の既定・全体の既定・js・config・記録の順に渡し、URL と題名だけを送る', () => {
		const page = browser();
		page.open('/docs/a', '題名');
		page.load();

		const denied = {
			ad_storage: 'denied',
			ad_user_data: 'denied',
			ad_personalization: 'denied',
		};
		const [regional, everyone, js, config, event, ...rest] = page.commands();
		assert.deepEqual(regional, [
			'consent',
			'default',
			{ ...denied, analytics_storage: 'denied', region: deniedRegions },
		]);
		assert.deepEqual(everyone, ['consent', 'default', { ...denied, analytics_storage: 'granted' }]);
		assert.equal(js[0], 'js');
		assert.deepEqual(config, [
			'config',
			MEASUREMENT_ID,
			{
				send_page_view: false,
				allow_google_signals: false,
				allow_ad_personalization_signals: false,
				page_location: `${origin}/`,
				page_referrer: '',
				page_title: '',
			},
		]);
		assert.deepEqual(event, [
			'event',
			'page_view',
			{
				send_to: MEASUREMENT_ID,
				page_location: `${origin}/docs/a`,
				page_title: '題名',
				page_referrer: '',
			},
		]);
		assert.deepEqual(rest, []);
	});

	it('部品の読み込みは1回だけで、続けて見たページも1件ずつ送る', () => {
		const page = browser();
		page.open('/docs/a');
		page.open('/docs/b');
		assert.deepEqual(page.sent(), []);
		page.load();
		page.open('/');
		assert.equal(page.scripts.length, 1);
		assert.deepEqual(page.sent(), [`${origin}/docs/a`, `${origin}/docs/b`, `${origin}/`]);
	});

	it('公開していないページは送らず、部品も読み込まない', () => {
		const page = browser();
		page.open('/docs/unknown');
		assert.deepEqual([page.scripts, page.commands()], [[], []]);
		assert.equal(page.win[disabledKey], true);
	});

	it('表示される前に次のページへ移ったら、移った先だけを送る', () => {
		const page = browser();
		page.view('/docs/a');
		page.view('/docs/b');
		page.paint();
		page.load();
		assert.deepEqual(page.sent(), [`${origin}/docs/b`]);
	});

	it('先読みされたページは、実際に表示されてから始める', () => {
		const page = browser({ prerendering: true });
		page.open('/docs/a');
		assert.deepEqual([page.scripts, page.commands()], [[], []]);
		page.doc.prerendering = false;
		page.emit('prerenderingchange');
		page.paint();
		page.load();
		assert.deepEqual(page.sent(), [`${origin}/docs/a`]);
	});
});

describe('GA4 の停止の印', () => {
	it('自分の記録を渡すとき以外は立てておき、Google の部品が自動で送る記録を止める', () => {
		const page = browser();
		assert.equal(page.win[disabledKey], true);
		page.open('/docs/a');
		assert.equal(page.win[disabledKey], true);

		const during: unknown[] = [];
		const layer = page.win.ossAnalyticsLayer ?? [];
		const push = layer.push.bind(layer);
		layer.push = (command) => {
			during.push(page.win[disabledKey]);
			return push(command);
		};
		page.load();
		assert.deepEqual(during, [false]);
		assert.equal(page.win[disabledKey], true);
		page.open('/docs/b');
		assert.deepEqual(during, [false, false]);
		assert.equal(page.win[disabledKey], true);
	});
});

describe('動かさないとき', () => {
	it('記録を渡すときに例外が起きても、停止の印を戻し、その後は送らない', () => {
		const page = browser();
		page.open('/docs/a');
		page.load();
		const layer = page.win.ossAnalyticsLayer ?? [];
		const push = layer.push.bind(layer);
		layer.push = () => {
			throw new Error('gtag');
		};
		page.open('/docs/b');
		assert.equal(page.win[disabledKey], true);
		layer.push = push;
		page.open('/');
		assert.deepEqual(page.sent(), [`${origin}/docs/a`]);
	});

	for (const prerendering of [false, true])
		it(`表示された時点で動かさない閲覧は、描画の前に許可へ変わっても送らない（先読み: ${prerendering}）`, () => {
			const page = browser({ allowed: false, prerendering });
			page.view('/docs/a');
			page.doc.prerendering = false;
			if (prerendering) page.emit('prerenderingchange');
			page.state.allowed = true;
			page.paint();
			assert.deepEqual([page.scripts, page.commands()], [[], []]);
		});

	it('何も読み込まず、停止の印を立て、このサイトの Cookie だけを消す', () => {
		const page = browser({ allowed: false });
		page.open('/docs/a');
		assert.deepEqual([page.scripts, page.commands()], [[], []]);
		assert.equal(page.win[disabledKey], true);
		assert.deepEqual(page.cookies, [
			'_ga_7CHFZXDRCT=; Path=/; Max-Age=0',
			'_ga_7CHFZXDRCT=; Path=/; Max-Age=0; Domain=example.test',
		]);
	});

	for (const event of ['pageshow', 'visibilitychange'])
		it(`途中で設定が変わったら、${event} で止め、渡す前の記録を捨てる`, () => {
			const page = browser();
			page.open('/docs/a');
			page.state.allowed = false;
			page.emit(event);
			assert.deepEqual(page.win.ossAnalyticsLayer, []);
			assert.equal(page.win[disabledKey], true);
			assert.equal(page.cookies.length, 2);
		});

	it('渡す直前にも確かめ、一度止めたら、許可へ戻っても開き直すまで送らない', () => {
		const page = browser();
		page.open('/docs/a');
		page.state.allowed = false;
		page.load();
		page.state.allowed = true;
		page.open('/docs/b');
		assert.deepEqual(page.sent(), []);
		assert.equal(page.scripts.length, 1);
		assert.equal(page.win[disabledKey], true);
	});

	for (const failure of ['読み込みの失敗', '時間切れ'])
		it(`${failure}の後は、ためた記録を捨て、もう送らない`, () => {
			const page = browser();
			page.open('/docs/a');
			if (failure === '時間切れ') page.expire();
			else page.scripts[0].onerror();
			page.load();
			page.open('/docs/b');
			assert.deepEqual(page.win.ossAnalyticsLayer, []);
			assert.equal(page.scripts.length, 1);
			assert.equal(page.win[disabledKey], true);
			assert.deepEqual(page.cookies, []);
			page.state.allowed = false;
			page.emit('pageshow');
			assert.equal(page.cookies.length, 2);
		});
});

it('公開しているページは、末端の経路だけから集める', () => {
	assert.deepEqual(
		publishedPaths([
			{ path: '/', exact: true },
			{ path: '/docs', routes: [{ path: '/docs', routes: [{ path: '/docs/a', exact: true }] }] },
			{ path: '*' },
		]),
		new Set(['/', '/docs/a'])
	);
});
