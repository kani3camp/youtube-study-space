import type * as Preset from '@docusaurus/preset-classic';
import type { Config } from '@docusaurus/types';
import { themes as prismThemes } from 'prism-react-renderer';
import thirdPartyLicenses from './src/licenses/plugin';

// ページの <title> 末尾に付くサイト名。Docusaurus の `title` は言語別に設定できないため、
// 処理中の言語（`docusaurus build` と `docusaurus start --locale` が設定する環境変数）で切り替える。
// トップページの <title> で名前が重ならないよう、各言語の `homepage.title` と揃える。
const siteTitles: Record<string, string> = {
	ja: 'YouTubeオンライン作業部屋 コマンド一覧',
	en: 'YouTube Study Space Commands',
	'zh-Hant': 'YouTube 線上學習空間指令',
	ko: 'YouTube 스터디 스페이스 명령어',
};
const siteTitle = siteTitles[process.env.DOCUSAURUS_CURRENT_LOCALE ?? 'ja'] ?? siteTitles.ja;

const config: Config = {
	title: siteTitle,
	favicon: 'img/favicon.ico',

	// Set the production url of your site here
	url: 'https://kani3camp.github.io',
	// Set the /<baseUrl>/ pathname under which your site is served
	// For GitHub pages deployment, it is often '/<projectName>/'
	baseUrl: '/youtube-study-space',
	// Don't use trailing slash for consistent SEO
	trailingSlash: false,

	// GitHub pages deployment config.
	organizationName: 'kani3camp', // Usually your GitHub org/user name.
	projectName: 'youtube-study-space', // Usually your repo name.
	deploymentBranch: 'docusaurus',

	onBrokenLinks: 'throw',

	i18n: {
		defaultLocale: 'ja',
		locales: ['ja', 'en', 'zh-Hant', 'ko'],
		path: 'i18n',
		localeConfigs: {
			ja: {
				label: '日本語',
				direction: 'ltr',
				htmlLang: 'ja',
			},
			en: {
				label: 'English',
				direction: 'ltr',
				htmlLang: 'en',
			},
			'zh-Hant': {
				label: '繁體中文',
				direction: 'ltr',
				htmlLang: 'zh-Hant',
			},
			ko: {
				label: '한국어',
				direction: 'ltr',
				htmlLang: 'ko',
			},
		},
	},

	themes: ['@docusaurus/theme-mermaid'],
	plugins: [thirdPartyLicenses],
	clientModules: ['./src/analytics/client.ts'],

	markdown: {
		mermaid: true,
		hooks: {
			onBrokenMarkdownLinks: 'warn',
		},
	},

	presets: [
		[
			'classic',
			{
				// 記事が無いため /blog を公開しない（サイトマップにも載せない）。
				blog: false,
				docs: {
					sidebarPath: './sidebars.ts',
					// Please change this to your repo.
					// Remove this to remove the "edit this page" links.
					editUrl: 'https://github.com/kani3camp/youtube-study-space/tree/dev/docs-site/',
				},
				theme: {
					customCss: './src/css/custom.css',
				},
			} satisfies Preset.Options,
		],
	],

	themeConfig: {
		// リンクを貼ったときの画像（OGP）。配信画面の写真（readme-hero.webp）を 1200×630 に整えたもの。
		// 言語ごとの文字入れはせず、4言語で共通に使う。
		image: 'img/social-card.jpg',
		docs: {
			sidebar: {
				hideable: true,
			},
		},
		navbar: {
			title: 'YouTubeオンライン作業部屋',
			logo: {
				alt: 'Site Logo',
				src: 'img/logo.svg',
			},
			items: [
				{
					type: 'docSidebar',
					sidebarId: 'tutorialSidebar',
					position: 'left',
					label: 'ドキュメント',
				},
				{
					type: 'localeDropdown',
					position: 'right',
				},
				{
					href: 'https://github.com/kani3camp/youtube-study-space',
					label: 'GitHub',
					position: 'right',
				},
			],
		},
		footer: {
			style: 'dark',
			links: [
				{
					title: 'ドキュメント',
					items: [
						{
							label: 'コマンド一覧',
							to: '/docs/essential',
						},
						{
							label: '公開資料',
							href: 'https://youtube-study-space.notion.site/5021213988a34747a7513f1067deb76d',
						},
					],
				},
				{
					title: 'コミュニティ',
					items: [
						{
							label: 'YouTubeコミュニティ',
							href: 'https://www.youtube.com/channel/UCXuD2XmPTdpVy7zmwbFVZWg/community',
						},
						{
							label: 'YouTubeメンバーシップ',
							href: 'https://www.youtube.com/channel/UCXuD2XmPTdpVy7zmwbFVZWg/join',
						},
						{
							label: 'Discord',
							href: 'https://discord.gg/h9SenAvawT',
						},
						{
							label: 'X',
							href: 'https://twitter.com/osr_soraride',
						},
					],
				},
				{
					title: 'More',
					items: [
						{
							label: 'GitHub',
							href: 'https://github.com/kani3camp/youtube-study-space',
						},
						{
							label: 'アクセス解析について',
							to: '/about-analytics',
						},
					],
				},
			],
			copyright: `Copyright © ${new Date().getFullYear()} らいど開発`,
		},
		prism: {
			theme: prismThemes.github,
			darkTheme: prismThemes.dracula,
		},
		colorMode: {
			defaultMode: 'dark',
			respectPrefersColorScheme: true,
		},
	} satisfies Preset.ThemeConfig,
};

export default config;
