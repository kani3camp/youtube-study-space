/** ランクの文字と王冠の色。白い札の上で 4.5:1 以上になる濃さにする。 */
export const rankColors = {
	1: '#4B5563',
	2: '#1F6B40',
	3: '#0F756F',
	4: '#2D57A8',
	5: '#4B3FA0',
	6: '#6B3795',
	7: '#A7286F',
	8: '#B92F43',
	9: '#A04410',
	10: '#70501A',
} as const satisfies Record<number, string>

export const rankBadgeBackground = '#FFFFFF'

export const getRankColor = (rank: number): string | undefined =>
	rankColors[rank as keyof typeof rankColors]
