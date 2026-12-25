import type { MenuItem, MenuLocale } from './menu-data.ts';

/** チャットに書くコマンド。番号はデータの値をそのまま使う。 */
export const orderCommand = (number: number): string => `!order ${number}`;

/** 注文した品を下げてもらうコマンド。 */
export const REMOVE_COMMAND = '!order -';

export type LocalizedName = {
	text: string;
	/** `text` の言語。外国語の名前がなく日本語で出すときは `ja`。読み上げの言語切り替えに使う。 */
	lang: string;
};

/** 現在の言語の名前を返す。なければ日本語の名前にする。 */
export function localizedName(item: MenuItem, locale: string): LocalizedName {
	const name = item.names[locale as MenuLocale];
	if (locale !== 'ja' && name) {
		return { text: name, lang: locale };
	}
	return { text: item.names.ja, lang: 'ja' };
}
