/**
 * 座席カードの寸法。基準の大きさ（一般 140×100、メンバー 230×150）での px で書き、
 * 実際の座席の大きさとの比（--seat-scale）を掛けて使う。
 * SeatBox.tsx の文字幅の計算と SeatBox.styles.ts の両方がここを参照する。
 */
export const generalSeatMetrics = {
	width: 140,
	height: 100,
	bodyInlinePadding: 5,
	nameSize: 18,
	workNameSizes: { oneLine: 27, twoLines: 22, min: 18 },
	nameOnlySize: 23,
} as const

export const memberSeatMetrics = {
	width: 230,
	height: 150,
	bodyLeft: 12,
	bodyRight: 8,
	avatarSize: 52,
	avatarGap: 10,
	nameSize: 20,
	// 作業名が2行のとき、作業名2行と名前の高さが、番号札・バッジの下から進み具合の線までの
	// 余白に収まる大きさまでにする。これより大きいと名前の下端が線に触れる。
	workNameSizes: { oneLine: 30, twoLines: 22, min: 20 },
	nameOnlySize: 28,
} as const
