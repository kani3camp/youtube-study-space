const dateFormats: Record<
	string,
	(date: Date, name: (options: Intl.DateTimeFormatOptions) => string) => string
> = {
	ja: (date, name) =>
		`${date.getMonth() + 1}月${date.getDate()}日（${name({ weekday: 'short' })}）`,
	ko: (date, name) =>
		`${date.getMonth() + 1}월 ${date.getDate()}일 (${name({ weekday: 'short' })})`,
	'zh-Hant': (date, name) =>
		`${date.getMonth() + 1}月${date.getDate()}日（${name({ weekday: 'short' })}）`,
	en: (date, name) =>
		`${name({ weekday: 'short' })}, ${name({ month: 'short' })} ${date.getDate()}`,
}

/** 年を付けず、曜日を付けた日付（例: 12月12日（土））。 */
export const formatMonitorDate = (date: Date, locale: string): string => {
	const name = (options: Intl.DateTimeFormatOptions) =>
		date.toLocaleDateString(locale, options)
	return (dateFormats[locale] ?? dateFormats.en)(date, name)
}

export const formatMonitorTime = (date: Date): string =>
	`${date.getHours()}:${date.getMinutes().toString().padStart(2, '0')}`
