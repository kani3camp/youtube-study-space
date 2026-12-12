/**
 * 累計作業時間に応じた座席の色。system/core/utils/seat_appearance.go の境目と色に合わせる。
 * fromHours 以上、次の fromHours 未満の人にその色が付く。
 */
export const cumulativeWorkColors = [
	{ fromHours: 0, hex: '#FFFFFF' },
	{ fromHours: 5, hex: '#FFD4CC' },
	{ fromHours: 10, hex: '#FF9580' },
	{ fromHours: 20, hex: '#FFC880' },
	{ fromHours: 30, hex: '#FFFB7F' },
	{ fromHours: 50, hex: '#D0FF80' },
	{ fromHours: 70, hex: '#9DFF7F' },
	{ fromHours: 100, hex: '#80FF95' },
	{ fromHours: 150, hex: '#80FFC8' },
	{ fromHours: 200, hex: '#80FFFB' },
	{ fromHours: 300, hex: '#80D0FF' },
	{ fromHours: 400, hex: '#809EFF' },
	{ fromHours: 500, hex: '#947FFF' },
	{ fromHours: 700, hex: '#C880FF' },
	{ fromHours: 1000, hex: '#FF7FFF' },
] as const

/** 座席の色の上に載せる番号の文字の色。どの色の上でも 4.5:1 以上になる。 */
export const seatNumberInk = '#2C2150'
