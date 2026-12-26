import type { Decorator } from '@storybook/nextjs-vite'
import { appWithTranslation, type SSRConfig } from 'next-i18next/pages'
import type { JSX, ReactNode } from 'react'
import en from '../public/locales/en/common.json'
import ja from '../public/locales/ja/common.json'
import ko from '../public/locales/ko/common.json'
import zhHant from '../public/locales/zh-Hant/common.json'

const initialI18nStore = {
	ja: { common: ja },
	ko: { common: ko },
	en: { common: en },
	'zh-Hant': { common: zhHant },
}

export const storyLocales = Object.keys(initialI18nStore)

const Translated = appWithTranslation(
	(({ children }: { children: ReactNode }) => children) as never,
) as unknown as (props: {
	pageProps: SSRConfig
	children: ReactNode
}) => JSX.Element

/** 配信画面と同じ翻訳ファイルで文言を表示する。言語はツールバーで切り替える。 */
export const withI18n: Decorator = (Story, { globals }) => {
	const locale = String(globals.locale ?? 'ja')
	return (
		<Translated
			key={locale}
			pageProps={{
				_nextI18Next: {
					initialI18nStore,
					initialLocale: locale,
					ns: ['common'],
					userConfig: {
						i18n: { defaultLocale: 'ja', locales: storyLocales },
						defaultNS: 'common',
						react: { useSuspense: false },
					},
				},
			}}
		>
			<Story />
		</Translated>
	)
}
