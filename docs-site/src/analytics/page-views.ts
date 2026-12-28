import { analyticsAllowed, deniedRegions } from './region.ts';

export const MEASUREMENT_ID = 'G-7CHFZXDRCT';

const DISABLE_KEY = `ga-disable-${MEASUREMENT_ID}` as const;
const LAYER = 'ossAnalyticsLayer';
const LOAD_TIMEOUT_MS = 5000;

/** NOTE: `l` で渡す名前は部品の本体に書き込まれて返るので、`LAYER` と必ず同じにする。 */
export const TAG_URL = `https://www.googletagmanager.com/gtag/js?id=${MEASUREMENT_ID}&l=${LAYER}`;

export type AnalyticsWindow = Pick<
	Window,
	'addEventListener' | 'requestAnimationFrame' | 'setTimeout' | 'clearTimeout'
> & {
	document: Document & { prerendering?: boolean };
	location: Pick<Location, 'origin' | 'hostname'>;
	[LAYER]?: unknown[];
	[DISABLE_KEY]?: boolean;
};

type Route = { path?: string | readonly string[]; exact?: boolean; routes?: Route[] };

/** 公開しているページのパス。404 の `*` と、下のページを束ねるだけの経路は入らない。 */
export function publishedPaths(routes: Route[]): Set<string> {
	return new Set(
		routes.flatMap((route) => [
			...(route.exact && typeof route.path === 'string' && !route.path.includes('*')
				? [route.path]
				: []),
			...publishedPaths(route.routes ?? []),
		])
	);
}

/**
 * ページを見た記録だけを GA4 へ送る。
 *
 * NOTE: `ga-disable` は、自分の記録を渡すあいだだけ外す。GA4 の「拡張計測」がオンだと、Google の部品が
 * ページ内の移動・外部リンク・スクロールなどを、クエリや # の付いた URL のまま自動で送るため。
 */
export function createPageViews(
	win: AnalyticsWindow,
	{
		origin,
		paths,
		allowed = analyticsAllowed,
	}: { origin: string; paths: ReadonlySet<string>; allowed?: () => boolean }
) {
	const doc = win.document;
	let state: 'idle' | 'loading' | 'ready' | 'stopped' = 'idle';
	let waiting: { path: string; title: string }[] = [];
	let latest = 0;

	win[DISABLE_KEY] = true;

	function gtag(..._args: unknown[]) {
		win[LAYER] ??= [];
		// biome-ignore lint/complexity/noArguments: gtag.js は、配列ではなく arguments の形だけを命令として読む。
		win[LAYER].push(arguments);
	}

	/** 開き直すまで止める。まだ渡していない記録は捨てる。 */
	function stop() {
		win[DISABLE_KEY] = true;
		if (state === 'loading') win[LAYER]?.splice(0);
		waiting = [];
		state = 'stopped';
	}

	function refuse() {
		stop();
		// NOTE: `_ga` は消さない。同じドメインのほかのサイトと共有しているため。
		const expired = `_ga_${MEASUREMENT_ID.slice(2)}=; Path=/; Max-Age=0`;
		doc.cookie = expired;
		// GA4 は Domain を付けて置く。
		doc.cookie = `${expired}; Domain=${win.location.hostname}`;
	}

	function start() {
		state = 'loading';
		const denied = {
			ad_storage: 'denied',
			ad_user_data: 'denied',
			ad_personalization: 'denied',
		};
		gtag('consent', 'default', { ...denied, analytics_storage: 'denied', region: deniedRegions });
		gtag('consent', 'default', { ...denied, analytics_storage: 'granted' });
		gtag('js', new Date());
		gtag('config', MEASUREMENT_ID, {
			send_page_view: false,
			allow_google_signals: false,
			allow_ad_personalization_signals: false,
			page_location: `${origin}/`,
			page_referrer: '',
			page_title: '',
		});

		const script = doc.createElement('script');
		const fail = () => {
			if (state === 'loading') stop();
		};
		const timer = win.setTimeout(fail, LOAD_TIMEOUT_MS);
		// NOTE: 列に積んだ関数は、部品が前の命令（config）まで済ませてから呼ばれる。それより前に記録を渡すと、
		// 停止の印を外している間に処理されず、最初のページの記録が落ちる。
		const ready = () => {
			win.clearTimeout(timer);
			if (state !== 'loading') return;
			state = 'ready';
			const views = waiting;
			waiting = [];
			for (const { path, title } of views) send(path, title);
		};
		win[LAYER]?.push(() => win.setTimeout(ready));
		script.async = true;
		script.referrerPolicy = 'no-referrer';
		script.src = TAG_URL;
		script.onerror = fail;
		doc.head.append(script);
	}

	function send(path: string, title: string) {
		if (state === 'stopped') return;
		if (!allowed()) return refuse();
		if (!paths.has(path)) return;
		if (state === 'idle') start();
		if (state === 'loading') {
			waiting.push({ path, title });
			return;
		}
		win[DISABLE_KEY] = false;
		try {
			gtag('event', 'page_view', {
				send_to: MEASUREMENT_ID,
				page_location: origin + path,
				page_title: title,
				page_referrer: '',
			});
		} catch {
			stop();
		} finally {
			win[DISABLE_KEY] = true;
		}
	}

	/** ページが表示されたときに呼ぶ。同じページの中の移動（# だけの変化など）では呼ばない。 */
	function view(path: string) {
		const token = ++latest;
		// 題名は次の描画の前に書き換わるので、描画を1回待ってから読む。
		const afterPaint = () =>
			win.requestAnimationFrame(() =>
				win.setTimeout(() => {
					if (token === latest) send(path, doc.title);
				})
			);
		// 表示された時点で動かさない閲覧は、描画を待つ間に設定が変わっても送らない。
		const shown = () => (allowed() ? afterPaint() : refuse());
		if (doc.prerendering) doc.addEventListener('prerenderingchange', shown, { once: true });
		else shown();
	}

	// 開いたままや「戻る」で再び表示されたときに、設定が変わっていれば止める。
	const recheck = () => {
		if (!doc.prerendering && !allowed()) refuse();
	};
	win.addEventListener('pageshow', recheck);
	doc.addEventListener('visibilitychange', recheck);

	return { view };
}
