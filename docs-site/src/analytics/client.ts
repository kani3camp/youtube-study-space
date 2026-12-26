import ExecutionEnvironment from '@docusaurus/ExecutionEnvironment';
import type { ClientModule } from '@docusaurus/types';
import siteConfig from '@generated/docusaurus.config';
import routes from '@generated/routes';
import { type AnalyticsWindow, createPageViews, publishedPaths } from './page-views.ts';

// 公開しているサイトだけで動かす。手元で `pnpm serve` した画面からは送らない。
const pageViews =
	ExecutionEnvironment.canUseDOM && window.location.origin === siteConfig.url
		? createPageViews(window as unknown as AnalyticsWindow, {
				origin: siteConfig.url,
				paths: publishedPaths(routes),
			})
		: undefined;

const clientModule: ClientModule = {
	onRouteDidUpdate({ location, previousLocation }) {
		if (location.pathname !== previousLocation?.pathname) pageViews?.view(location.pathname);
	},
};

export default clientModule;
