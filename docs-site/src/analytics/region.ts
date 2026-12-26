// アクセス解析を動かしてよい閲覧かを、Google へつなぐ前に、ブラウザの設定だけで決める。
// 何にも依存しない1つのファイルに保つ（ほかのサイトでも、同じ中身を使えるようにするため）。

/**
 * 動かしてよい時間帯。日本・韓国・台湾・香港・米国だけを指すと確かめたもの。
 * ここにない名前（知らない名前・`UTC`・`Etc/*` を含む）では動かさない。
 *
 * NOTE: tzdata の zone1970.tab で、対象外の国と同じ組になる時間帯は入れない（`region.test.ts` で照らす）。
 * `Asia/Tokyo` だけは例外。同じ組のオーストラリア（AU）は観測所1か所（Eyre Bird Observatory）
 * だけで、これを外すと日本の利用者を数えられないため。
 * `America/Phoenix`（とその別名の `US/Arizona`・`MST`）と `America/Puerto_Rico` は、カナダと同じ組。
 * `EST5EDT` や `HST` のような国名のない略号も、どの国の設定か分からないので入れない。
 */
export const allowedTimeZones: readonly string[] = [
	// 日本・韓国・台湾・香港
	'Asia/Tokyo',
	'Japan',
	'Asia/Seoul',
	'ROK',
	'Asia/Taipei',
	'ROC',
	'Asia/Hong_Kong',
	'Hongkong',
	// 米国
	'America/Adak',
	'America/Anchorage',
	'America/Boise',
	'America/Chicago',
	'America/Denver',
	'America/Detroit',
	'America/Indiana/Indianapolis',
	'America/Indiana/Knox',
	'America/Indiana/Marengo',
	'America/Indiana/Petersburg',
	'America/Indiana/Tell_City',
	'America/Indiana/Vevay',
	'America/Indiana/Vincennes',
	'America/Indiana/Winamac',
	'America/Juneau',
	'America/Kentucky/Louisville',
	'America/Kentucky/Monticello',
	'America/Los_Angeles',
	'America/Menominee',
	'America/Metlakatla',
	'America/New_York',
	'America/Nome',
	'America/North_Dakota/Beulah',
	'America/North_Dakota/Center',
	'America/North_Dakota/New_Salem',
	'America/Sitka',
	'America/Yakutat',
	'Pacific/Honolulu',
	// 米国の古い別名（ブラウザによっては、今もこの名前を返す）
	'America/Atka',
	'America/Fort_Wayne',
	'America/Indianapolis',
	'America/Knox_IN',
	'America/Louisville',
	'America/Shiprock',
	'Navajo',
	'US/Alaska',
	'US/Aleutian',
	'US/Central',
	'US/East-Indiana',
	'US/Eastern',
	'US/Hawaii',
	'US/Indiana-Starke',
	'US/Michigan',
	'US/Mountain',
	'US/Pacific',
];

/**
 * Google 側でも解析の保存を断る国と地域（ISO 3166）。時間帯の設定が実際の場所と違う人への備え。
 * 自分の国コードを持つ、EU の一部の地域と英国の周りの地域も入れる。
 */
export const deniedRegions: readonly string[] = [
	// EU
	...['AT', 'BE', 'BG', 'HR', 'CY', 'CZ', 'DK', 'EE', 'FI', 'FR', 'DE', 'GR', 'HU', 'IE'],
	...['IT', 'LV', 'LT', 'LU', 'MT', 'NL', 'PL', 'PT', 'RO', 'SK', 'SI', 'ES', 'SE'],
	// EU の海外の地域とオーランド諸島
	...['GP', 'MQ', 'GF', 'MF', 'RE', 'YT', 'AX'],
	// EU に囲まれた小さな国（アンドラ・モナコ・サンマリノ・バチカン）
	...['AD', 'MC', 'SM', 'VA'],
	// EEA（スヴァールバルを含む）
	...['IS', 'LI', 'NO', 'SJ'],
	// 英国と周りの地域、スイス、カナダ
	...['GB', 'GI', 'GG', 'IM', 'JE', 'CH', 'CA'],
];

type PrivacySignals = { globalPrivacyControl?: unknown };

/** 動かしてよいか。1つでも分からないことがあれば `false`。 */
export function analyticsAllowed(
	browser: () => PrivacySignals = () => navigator as PrivacySignals,
	timeZone: () => unknown = () => Intl.DateTimeFormat().resolvedOptions().timeZone
): boolean {
	try {
		if (browser().globalPrivacyControl) return false;
		return allowedTimeZones.includes(timeZone() as string);
	} catch {
		return false;
	}
}
