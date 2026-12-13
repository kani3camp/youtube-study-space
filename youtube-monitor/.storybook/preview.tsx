import { Global as EmotionGlobal } from '@emotion/react'
import { withThemeFromJSXProvider } from '@storybook/addon-themes'
import type { Preview } from '@storybook/nextjs-vite'
import 'react-circular-progressbar/dist/styles.css'
import { globalStyle } from '../src/styles/global.styles'
import { storyLocales, withI18n } from './with-i18n'

const GlobalStyles = () => <EmotionGlobal styles={globalStyle} />

const preview: Preview = {
	globalTypes: {
		locale: {
			description: '表示する言語',
			toolbar: { title: '言語', icon: 'globe', items: storyLocales },
		},
	},
	initialGlobals: { locale: 'ja' },
	parameters: {
		// addon-docs 等の Controls 表示で使われるマッチャー設定（SB10 では addon-essentials が addon-docs に統合）
		controls: {
			matchers: {
				color: /(background|color)$/i,
				date: /Date$/i,
			},
		},
	},

	decorators: [
		withI18n,
		withThemeFromJSXProvider({
			GlobalStyles,
		}),
	],
}

export default preview
