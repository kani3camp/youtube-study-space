import { localeResources } from '../dev/test-translation'

const placeholders = (text: string) =>
	[...text.matchAll(/\{\{\w+\}\}/g)].map(([name]) => name).sort()

describe('locales', () => {
	test.each(Object.keys(localeResources))(
		'%s has every key of ja with the same placeholders',
		(locale) => {
			const resources = localeResources[locale]
			expect(Object.keys(resources).sort()).toEqual(
				Object.keys(localeResources.ja).sort(),
			)
			for (const [key, text] of Object.entries(localeResources.ja)) {
				expect(resources[key].trim(), key).not.toBe('')
				expect(placeholders(resources[key]), key).toEqual(placeholders(text))
			}
		},
	)
})
