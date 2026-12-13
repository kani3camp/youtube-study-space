import en from '../../public/locales/en/common.json'
import ja from '../../public/locales/ja/common.json'
import ko from '../../public/locales/ko/common.json'
import zhHant from '../../public/locales/zh-Hant/common.json'

export const localeResources: Record<string, Record<string, string>> = {
	ja,
	en,
	ko,
	'zh-Hant': zhHant,
}

/** テストで next-i18next の代わりに使い、実際の翻訳ファイルの文言を返す。 */
export const translate =
	(locale = 'ja') =>
	(key: string, values: Record<string, unknown> = {}): string => {
		const template = localeResources[locale][key]
		if (template === undefined) {
			throw new Error(`missing translation: ${locale} ${key}`)
		}
		return template.replace(/\{\{(\w+)\}\}/g, (_, name) => String(values[name]))
	}

const t = translate()

export const mockTranslationModule = () => ({
	useTranslation: () => ({ t, i18n: { language: 'ja' } }),
})
