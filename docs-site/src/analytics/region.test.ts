import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { allowedTimeZones, analyticsAllowed, deniedRegions } from './region.ts';

const allowed = (timeZone: unknown, globalPrivacyControl?: unknown) =>
	analyticsAllowed(
		() => ({ globalPrivacyControl }),
		() => timeZone
	);

const timeZonesOf = (region: string): string[] => {
	const locale = new Intl.Locale(`und-${region}`) as Intl.Locale & {
		getTimeZones(): string[] | undefined;
	};
	return locale.getTimeZones() ?? [];
};

/** 時間帯を持つ国と地域（ISO 3166）の全部と、その時間帯。 */
const regions = [...'ABCDEFGHIJKLMNOPQRSTUVWXYZ']
	.flatMap((a) => [...'ABCDEFGHIJKLMNOPQRSTUVWXYZ'].map((b) => a + b))
	.map((region) => ({ region, timeZones: timeZonesOf(region) }))
	.filter(({ timeZones }) => timeZones.length > 0);

const canonical = (timeZone: string) =>
	new Intl.DateTimeFormat('en', { timeZone }).resolvedOptions().timeZone;

// 解析を動かさないと決めた国の時間帯。実行する Node の時間帯の情報が変わっても見落とさないよう、固定でも持つ。
const europe =
	'Amsterdam Andorra Athens Belfast Belgrade Berlin Bratislava Brussels Bucharest Budapest Busingen Copenhagen Dublin Gibraltar Guernsey Helsinki Isle_of_Man Jersey Lisbon Ljubljana London Luxembourg Madrid Malta Mariehamn Monaco Nicosia Oslo Paris Podgorica Prague Riga Rome San_Marino Sarajevo Skopje Sofia Stockholm Tallinn Vaduz Vatican Vienna Vilnius Warsaw Zagreb Zurich'
		.split(' ')
		.map((name) => `Europe/${name}`);
const refused = [
	...europe,
	// EU・EEA の、Europe/ で始まらない時間帯と古い別名
	...['Africa/Ceuta', 'Arctic/Longyearbyen', 'Asia/Famagusta', 'Asia/Nicosia'],
	...['Atlantic/Azores', 'Atlantic/Canary', 'Atlantic/Jan_Mayen', 'Atlantic/Madeira'],
	...['Atlantic/Reykjavik', 'America/Cayenne', 'America/Guadeloupe', 'America/Marigot'],
	...['America/Martinique', 'Indian/Mayotte', 'Indian/Reunion', 'CET', 'EET', 'Eire', 'GB'],
	...['GB-Eire', 'Iceland', 'MET', 'Poland', 'Portugal', 'WET'],
	// カナダ
	...['America/Atikokan', 'America/Blanc-Sablon', 'America/Cambridge_Bay', 'America/Creston'],
	...['America/Coral_Harbour', 'America/Dawson', 'America/Dawson_Creek', 'America/Edmonton'],
	...['America/Fort_Nelson', 'America/Glace_Bay', 'America/Goose_Bay', 'America/Halifax'],
	...['America/Inuvik', 'America/Iqaluit', 'America/Moncton', 'America/Montreal'],
	...['America/Nipigon', 'America/Pangnirtung', 'America/Rainy_River', 'America/Rankin_Inlet'],
	...['America/Regina', 'America/Resolute', 'America/St_Johns', 'America/Swift_Current'],
	...['America/Thunder_Bay', 'America/Toronto', 'America/Vancouver', 'America/Whitehorse'],
	...['America/Winnipeg', 'America/Yellowknife', 'Canada/Atlantic', 'Canada/Central'],
	...['Canada/Eastern', 'Canada/Mountain', 'Canada/Newfoundland', 'Canada/Pacific'],
	...['Canada/Saskatchewan', 'Canada/Yukon'],
	// 対象外の国と同じ時間帯にまとめられることがあるもの
	...['Africa/Abidjan', 'Africa/Nairobi', 'America/Panama', 'America/Phoenix'],
	...['America/Port_of_Spain', 'America/Puerto_Rico', 'Asia/Dubai', 'Indian/Maldives'],
	...['EST', 'MST', 'US/Arizona', 'EST5EDT', 'CST6CDT', 'MST7MDT', 'PST8PDT', 'HST'],
	// 地域を表さないもの
	...['UTC', 'GMT', 'GMT0', 'GMT+0', 'GMT-0', 'UCT', 'Universal', 'Zulu', 'Greenwich'],
	...['Etc/UTC', 'Etc/GMT', 'Etc/GMT-9', 'Etc/Unknown', 'Factory', '+09:00'],
];

// tzdata 2026f の zone1970.tab から、5つの国と地域のどれかを含む行を全部写したもの（国の組と時間帯）。
// 版を上げるとき: grep -v '^#' zone1970.tab | cut -f1,3 | grep -E '^[A-Z,]*(JP|KR|TW|HK|US)'
const zone1970: [countries: string, timeZones: string][] = [
	['HK', 'Asia/Hong_Kong'],
	['JP,AU', 'Asia/Tokyo'],
	['KR', 'Asia/Seoul'],
	['TW', 'Asia/Taipei'],
	['US,CA', 'America/Phoenix'],
	[
		'US',
		[
			'America/New_York America/Detroit America/Kentucky/Louisville America/Kentucky/Monticello',
			'America/Indiana/Indianapolis America/Indiana/Vincennes America/Indiana/Winamac',
			'America/Indiana/Marengo America/Indiana/Petersburg America/Indiana/Vevay America/Chicago',
			'America/Indiana/Tell_City America/Indiana/Knox America/Menominee',
			'America/North_Dakota/Center America/North_Dakota/New_Salem America/North_Dakota/Beulah',
			'America/Denver America/Boise America/Los_Angeles America/Anchorage America/Juneau',
			'America/Sitka America/Metlakatla America/Yakutat America/Nome America/Adak Pacific/Honolulu',
		].join(' '),
	],
];

describe('アクセス解析を動かしてよい時間帯', () => {
	it('対象外の国と同じ組の時間帯は、Asia/Tokyo のほかに入っていない', () => {
		for (const [countries, timeZones] of zone1970)
			for (const timeZone of timeZones.split(' '))
				assert.equal(
					allowed(timeZone),
					!countries.includes(',') || timeZone === 'Asia/Tokyo',
					`${timeZone}: ${countries}`
				);
		const known = new Set(zone1970.flatMap(([, timeZones]) => timeZones.split(' ')).map(canonical));
		for (const timeZone of allowedTimeZones)
			assert.ok(known.has(canonical(timeZone)), `${timeZone} の元の時間帯が表にない`);
	});

	it('一覧は、日本・韓国・台湾・香港・米国の決めた名前だけ', () => {
		assert.deepEqual(
			[...allowedTimeZones].sort(),
			[
				'America/Adak America/Anchorage America/Atka America/Boise America/Chicago America/Denver',
				'America/Detroit America/Fort_Wayne America/Indiana/Indianapolis America/Indiana/Knox',
				'America/Indiana/Marengo America/Indiana/Petersburg America/Indiana/Tell_City',
				'America/Indiana/Vevay America/Indiana/Vincennes America/Indiana/Winamac',
				'America/Indianapolis America/Juneau America/Kentucky/Louisville',
				'America/Kentucky/Monticello America/Knox_IN America/Los_Angeles America/Louisville',
				'America/Menominee America/Metlakatla America/New_York America/Nome',
				'America/North_Dakota/Beulah America/North_Dakota/Center America/North_Dakota/New_Salem',
				'America/Shiprock America/Sitka America/Yakutat Asia/Hong_Kong Asia/Seoul Asia/Taipei',
				'Asia/Tokyo Hongkong Japan Navajo Pacific/Honolulu ROC ROK US/Alaska US/Aleutian',
				'US/Central US/East-Indiana US/Eastern US/Hawaii US/Indiana-Starke US/Michigan',
				'US/Mountain US/Pacific',
			].flatMap((line) => line.split(' '))
		);
		for (const timeZone of allowedTimeZones) assert.equal(allowed(timeZone), true, timeZone);
	});

	it('古い別名も含めて、5つの国と地域のどれか1つだけの時間帯である', () => {
		for (const timeZone of allowedTimeZones) {
			const found = regions
				.filter(({ timeZones }) => timeZones.includes(canonical(timeZone)))
				.map(({ region }) => region);
			assert.equal(found.length, 1, `${timeZone}: ${found}`);
			assert.ok(['JP', 'KR', 'TW', 'HK', 'US'].includes(found[0]), `${timeZone}: ${found}`);
		}
	});

	it('対象外の国、共有されうる時間帯、地域の分からない時間帯では動かさない', () => {
		for (const timeZone of refused) assert.equal(allowed(timeZone), false, timeZone);
	});

	it('Google 側で断る国と地域の時間帯は、1つも許可しない', () => {
		for (const region of deniedRegions) {
			assert.ok(timeZonesOf(region).length > 0, `${region} の時間帯が取れない`);
			for (const timeZone of timeZonesOf(region))
				assert.equal(allowed(timeZone), false, `${region}: ${timeZone}`);
		}
	});

	it('取れない・空・知らない名前・書き方の違う名前では動かさない', () => {
		for (const timeZone of [
			undefined,
			null,
			'',
			9,
			{},
			'Asia/Nowhere',
			'asia/tokyo',
			' Asia/Tokyo',
		])
			assert.equal(allowed(timeZone), false, String(timeZone));
		const fail = () => {
			throw new Error('unavailable');
		};
		assert.equal(
			analyticsAllowed(() => ({}), fail),
			false
		);
		assert.equal(
			analyticsAllowed(fail, () => 'Asia/Tokyo'),
			false
		);
	});
});

it('Global Privacy Control がオンなら、許可した時間帯でも動かさない', () => {
	assert.equal(allowed('Asia/Tokyo', true), false);
	assert.equal(allowed('Asia/Tokyo', '1'), false);
	assert.equal(allowed('Asia/Tokyo', false), true);
	assert.equal(allowed('Asia/Tokyo', undefined), true);
});

it('Google 側で断る国は、EU 27・EEA 3・英国・スイス・カナダと、EU に囲まれた小さな国を全部含む', () => {
	const required =
		'AT BE BG CY CZ DE DK EE ES FI FR GR HR HU IE IT LT LU LV MT NL PL PT RO SE SI SK IS LI NO GB CH CA AD MC SM VA';
	for (const region of required.split(' ')) assert.ok(deniedRegions.includes(region), region);
	for (const region of ['JP', 'KR', 'TW', 'HK', 'US'])
		assert.ok(!deniedRegions.includes(region), region);
});
