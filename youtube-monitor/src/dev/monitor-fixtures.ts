import { Timestamp } from 'firebase/firestore'
import type { LayoutPageProps } from '../components/SeatsPage'
import { resolveRoomConfig, roomConfigs } from '../rooms/rooms-config'
import type { Menu, Seat, WorkNameTrend } from '../types/api'
import type { RoomLayout } from '../types/room-layout'

/**
 * 実環境につながずに配信画面を確認するための仮のデータ。
 * 名前・作業名・メニューは実在のものではない。
 */

const svgDataUrl = (svg: string): string =>
	`data:image/svg+xml,${encodeURIComponent(svg)}`

const coffeeImage = svgDataUrl(
	`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 60 60" width="76" height="76"><path d="M25 10c-3-3 3-4.5 0-8M35 10c-3-3 3-4.5 0-8" fill="none" stroke="#998699" stroke-opacity="0.6" stroke-width="3" stroke-linecap="round"></path><ellipse cx="30" cy="54" rx="23" ry="4" fill="#CFBFE6"></ellipse><path d="M44 26h4.5a7.5 7.5 0 0 1 0 15H43" fill="none" stroke="#A88BD4" stroke-width="5" stroke-linecap="round"></path><path d="M11 19h38v19a13 13 0 0 1-13 13H24a13 13 0 0 1-13-13z" fill="#BBA1E2"></path><path d="M40 19h9v19a13 13 0 0 1-13 13h-4c5-3 8-8 8-14z" fill="#A88BD4"></path><ellipse cx="30" cy="19" rx="19" ry="5.5" fill="#DCCDF2"></ellipse><ellipse cx="30" cy="19.6" rx="15.5" ry="3.8" fill="#6A4330"></ellipse></svg>`,
)
const teaImage = svgDataUrl(
	`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 60 60" width="76" height="76"><path d="M25 10c-3-3 3-4.5 0-8M35 10c-3-3 3-4.5 0-8" fill="none" stroke="#998699" stroke-opacity="0.6" stroke-width="3" stroke-linecap="round"></path><ellipse cx="30" cy="54" rx="23" ry="4" fill="#EBCFB0"></ellipse><path d="M49 27c8-2 9 10-4 12" fill="none" stroke="#E0AA7B" stroke-width="5" stroke-linecap="round"></path><path d="M8 22h44c0 18-8 29-17 29H25C16 51 8 40 8 22z" fill="#F1C59D"></path><path d="M42 22h10c0 18-8 29-17 29h-4c7-4 11-14 11-29z" fill="#E0AA7B"></path><ellipse cx="30" cy="22" rx="22" ry="5.8" fill="#FBE3CB"></ellipse><ellipse cx="30" cy="22.7" rx="18" ry="4" fill="#C7672F"></ellipse><path d="M20 25v9" stroke="#FFF7EC" stroke-width="1.8" stroke-linecap="round"></path><rect x="15.5" y="33" width="9" height="10" rx="2.2" fill="#7FB38F"></rect></svg>`,
)

export const fixtureMenuItems: Menu[] = [
	{ code: 'coffee', name: 'コーヒー', image: coffeeImage },
	{ code: 'tea', name: '紅茶', image: teaImage },
]

export const longNameMenuItems: Menu[] = [
	{ code: 'coffee', name: 'ホットチョコレート', image: coffeeImage },
	{ code: 'tea', name: 'アールグレイミルクティー', image: teaImage },
]

export const fixtureMenuImageMap: Map<string, string> = new Map(
	fixtureMenuItems.map(({ code, image }) => [code, image]),
)

export type SeatFixture = {
	id: number
	color: string
	name: string
	work: string
	menu?: boolean
	isBreak?: boolean
	rank?: number
	stars?: number
	elapsedMin?: number
	remainingMin?: number
}

const minutesFromNow = (minutes: number): Timestamp =>
	Timestamp.fromMillis(Date.now() + minutes * 60 * 1000)

export const createSeatFixture = ({
	id,
	color,
	name,
	work,
	menu = false,
	isBreak = false,
	rank,
	stars = 0,
	elapsedMin = 30,
	remainingMin = 60,
}: SeatFixture): Seat => {
	// 経過と残りは切り捨てて表示するため、境目で値が揺れないよう半分ずらす。
	const enteredAt = minutesFromNow(-elapsedMin - 0.5)
	const until = minutesFromNow(remainingMin + 0.5)
	return {
		seat_id: id,
		user_id: `fixture-user-${id}`,
		user_display_name: name,
		work_name: work,
		entered_at: enteredAt,
		until,
		appearance: {
			schema_version: 2,
			top_bar_color: color,
			rank: rank ?? 1,
			rank_visible: rank !== undefined,
			num_stars: stars,
		},
		menu_code: menu ? 'coffee' : '',
		state: isBreak ? 'break' : 'work',
		current_state_started_at: enteredAt,
		current_state_until: until,
		cumulative_work_sec: 0,
		daily_cumulative_work_sec: 0,
		user_profile_image_url: '/images/sample_profile.svg',
	}
}

type FixtureRoom = {
	/** 本番のルーム構成での位置（0始まり） */
	pageIndex: number
	/**
	 * seats の id を、その部屋の何番目の席か（1始まり）として、本番と同じ通し番号に直す。
	 * 省略すると、表示する部屋の番号を 1 から始める。
	 */
	productionSeatNumbers?: boolean
	seats: SeatFixture[]
	/**
	 * 表示しない別の部屋にも座っている人を置く。画面の人数を、全部屋の合計にするため。
	 * productionSeatNumbers と同じく、id はその部屋の何番目の席か（1始まり）。
	 */
	otherRooms?: { pageIndex: number; seats: SeatFixture[] }[]
}

const productionRooms = resolveRoomConfig(roomConfigs.PROD)

export const fixtureRooms = {
	/** 雨のカフェ */
	cafeRainy: {
		pageIndex: 2,
		seats: [
			{ id: 1, color: '#FFC880', name: 'さくら', work: '英単語', menu: true },
			{ id: 2, color: '#9DFF7F', name: 'そら', work: '数学の過去問', rank: 6 },
			{ id: 4, color: '#80D0FF', name: 'しずく', work: '卒論の執筆' },
			{
				id: 5,
				color: '#FFFB7F',
				name: 'たぬき',
				work: 'ひと休み',
				isBreak: true,
			},
			{ id: 7, color: '#D0FF80', name: 'ゆず', work: 'TOEICリスニング' },
			{ id: 9, color: '#FFD4CC', name: 'もち', work: '読書', menu: true },
			{ id: 11, color: '#FFFFFF', name: 'ことり', work: '' },
		],
	},
	/** 大部屋 */
	chabio2: {
		pageIndex: 0,
		seats: [
			{ id: 2, color: '#FFC880', name: 'さくら', work: '英単語', menu: true },
			{ id: 3, color: '#9DFF7F', name: 'そら', work: '数学の過去問', rank: 6 },
			{ id: 5, color: '#FFF', name: 'ことり', work: '' },
			{ id: 7, color: '#80D0FF', name: 'しずく', work: '卒論の執筆' },
			{ id: 8, color: '#FFFB7F', name: 'たぬき', work: '休憩', isBreak: true },
			{ id: 10, color: '#FF9580', name: 'あおい', work: '簿記2級', rank: 2 },
			{ id: 12, color: '#D0FF80', name: 'ゆず', work: 'TOEICリスニング' },
			{ id: 13, color: '#FFD4CC', name: 'もち', work: '読書', menu: true },
			{
				id: 16,
				color: '#C880FF',
				name: 'みかん',
				work: 'コーディング',
				rank: 9,
			},
			{ id: 19, color: '#80FFC8', name: 'ペンギン', work: '資格試験の勉強' },
			{
				id: 21,
				color: '#FFC880',
				name: 'ひなた',
				work: 'レポート',
				isBreak: true,
			},
			{ id: 24, color: '#FFF', name: 'くじら', work: '部屋の片付け' },
			{ id: 25, color: '#809EFF', name: 'こはく', work: '古文の復習' },
			{
				id: 27,
				color: '#FF7FFF',
				name: 'れもん',
				work: 'イラスト制作',
				stars: 2,
			},
			{ id: 29, color: '#80FF95', name: 'すず', work: '確定申告' },
			{ id: 32, color: '#FFFB7F', name: 'つばめ', work: '物理', rank: 4 },
			{ id: 34, color: '#FFD4CC', name: 'こむぎ', work: '' },
			{ id: 36, color: '#80FFFB', name: 'かえで', work: '日記', menu: true },
			{ id: 38, color: '#FF9580', name: 'ほたる', work: 'プレゼン資料作成' },
			{ id: 41, color: '#9DFF7F', name: 'うみ', work: '韓国語' },
		],
	},
	/** 月夜のブース */
	moonNight1: {
		pageIndex: 5,
		seats: [
			{
				id: 1,
				color: '#C880FF',
				name: 'みかん',
				work: 'コーディング',
				rank: 9,
			},
			{
				id: 2,
				color: '#FF7FFF',
				name: 'れもん',
				work: 'イラスト制作',
				stars: 2,
			},
			{ id: 4, color: '#FFFFFF', name: 'くじら', work: '読書', menu: true },
			{ id: 5, color: '#FFFB7F', name: 'つばめ', work: '物理', rank: 4 },
			{ id: 7, color: '#80FFC8', name: 'ペンギン', work: '資格試験の勉強' },
			{ id: 8, color: '#80FFFB', name: 'かえで', work: '日記' },
			{ id: 10, color: '#FFD4CC', name: 'こむぎ', work: '' },
			{ id: 11, color: '#FF9580', name: 'ほたる', work: 'プレゼン資料作成' },
		],
	},
	/** 書斎（メンバー） */
	bookOffice: {
		pageIndex: 7,
		seats: [
			{
				id: 1,
				color: '#80D0FF',
				name: 'さくら',
				work: '英語長文の音読',
				rank: 7,
				elapsedMin: 84,
				remainingMin: 36,
			},
			{
				id: 3,
				color: '#9DFF7F',
				name: 'たぬき',
				work: 'データベースの設計とレビュー',
				menu: true,
				elapsedMin: 42,
				remainingMin: 78,
			},
			{
				id: 4,
				color: '#FFC880',
				name: 'あおい',
				work: '',
				elapsedMin: 12,
				remainingMin: 108,
			},
			{
				id: 6,
				color: '#C880FF',
				name: 'しずく',
				work: '昼ごはん',
				isBreak: true,
				elapsedMin: 131,
				remainingMin: 49,
			},
			{
				id: 7,
				color: '#FF7FFF',
				name: 'れもん',
				work: '統計検定',
				stars: 1,
				elapsedMin: 65,
				remainingMin: 25,
			},
		],
	},
	/**
	 * docs-site の「画面の見方」に載せる画面写真用。
	 * 席の名前は、実在の利用者と取り違えない明らかな見本にする。
	 */
	guideGeneral: {
		pageIndex: 2,
		productionSeatNumbers: true,
		otherRooms: [
			{
				pageIndex: 0,
				seats: [
					{ id: 3, color: '#FFD4CC', name: 'Sample N', work: '数学' },
					{ id: 8, color: '#FFFB7F', name: 'Sample P', work: '英語の宿題' },
					{ id: 12, color: '#80D0FF', name: 'Sample Q', work: '資格試験' },
				],
			},
			{
				pageIndex: 7,
				seats: [
					{ id: 2, color: '#C880FF', name: 'Sample R', work: '統計検定' },
					{ id: 5, color: '#9DFF7F', name: 'Sample S', work: '読書' },
				],
			},
		],
		seats: [
			{
				id: 1,
				color: '#FF7FFF',
				name: 'Sample A',
				work: '英単語',
				stars: 20,
				elapsedMin: 95,
			},
			{
				id: 2,
				color: '#9DFF7F',
				name: 'Sample B',
				work: 'プログラミング',
				rank: 7,
				elapsedMin: 48,
			},
			{
				id: 4,
				color: '#FFC880',
				name: 'Sample C',
				work: '卒論の執筆',
				elapsedMin: 62,
			},
			{
				id: 5,
				color: '#FFFB7F',
				name: 'Sample D',
				work: 'ひと休み',
				isBreak: true,
				elapsedMin: 110,
			},
			{
				id: 7,
				color: '#D0FF80',
				name: 'Sample E',
				work: '簿記2級',
				elapsedMin: 25,
			},
			{
				id: 9,
				color: '#FFD4CC',
				name: 'Sample F',
				work: '読書',
				menu: true,
				elapsedMin: 36,
			},
			{ id: 11, color: '#FFFFFF', name: 'Sample G', work: '', elapsedMin: 5 },
		],
	},
	guideMember: {
		pageIndex: 7,
		productionSeatNumbers: true,
		seats: [
			{
				id: 1,
				color: '#80D0FF',
				name: 'Sample H',
				work: '英語長文の音読',
				rank: 7,
				elapsedMin: 124,
				remainingMin: 356,
			},
			{
				id: 3,
				color: '#9DFF7F',
				name: 'Sample J',
				work: 'データベースの設計',
				menu: true,
				elapsedMin: 42,
				remainingMin: 78,
			},
			{
				id: 4,
				color: '#FFC880',
				name: 'Sample K',
				work: '',
				elapsedMin: 12,
				remainingMin: 108,
			},
			{
				id: 6,
				color: '#C880FF',
				name: 'Sample L',
				work: '昼ごはん',
				isBreak: true,
				elapsedMin: 131,
				remainingMin: 49,
			},
			{
				id: 7,
				color: '#FF7FFF',
				name: 'Sample M',
				work: '統計検定',
				stars: 20,
				elapsedMin: 65,
				remainingMin: 25,
			},
		],
	},
} as const satisfies Record<string, FixtureRoom>

export type FixtureRoomName = keyof typeof fixtureRooms

export const fixtureRoomNames = Object.keys(fixtureRooms)

const toPages = (
	layouts: RoomLayout[],
	memberOnly: boolean,
): LayoutPageProps[] => {
	let nextSeatId = 1
	return layouts.map((roomLayout) => {
		const firstSeatId = nextSeatId
		nextSeatId += roomLayout.seats.length
		return {
			roomLayout,
			firstSeatId,
			memberOnly,
			usedSeats: [],
			display: false,
			menuImageMap: fixtureMenuImageMap,
		}
	})
}

export type FixturePages = {
	pages: LayoutPageProps[]
	currentPageIndex: number
	seats: Seat[]
}

/** 通常時の本番と同じ部屋数で、1部屋だけに人がいる状態を作る。席番号はその部屋だけで数える。 */
export const createRoomPages = (roomName: FixtureRoomName): FixturePages => {
	const room: FixtureRoom = fixtureRooms[roomName]
	const { pageIndex, seats: seatFixtures } = room
	const allPages = [
		...toPages(productionRooms.generalBasicRooms, false),
		...toPages(productionRooms.memberBasicRooms, true),
	]
	const firstSeatId = room.productionSeatNumbers
		? allPages[pageIndex].firstSeatId
		: 1
	const seats = seatFixtures.map((seat) =>
		createSeatFixture({ ...seat, id: firstSeatId + seat.id - 1 }),
	)
	// 表示しない部屋の番号は、表示する部屋と重ならない位置へずらす。
	const hiddenOffset = 1000
	const otherSeats = new Map<number, Seat[]>(
		(room.otherRooms ?? []).map(({ pageIndex: otherIndex, seats: others }) => [
			otherIndex,
			others.map((seat) =>
				createSeatFixture({
					...seat,
					id: allPages[otherIndex].firstSeatId + hiddenOffset + seat.id - 1,
				}),
			),
		]),
	)
	const pages = allPages.map((page, index) =>
		index === pageIndex
			? { ...page, display: true, firstSeatId, usedSeats: seats }
			: {
					...page,
					firstSeatId: page.firstSeatId + hiddenOffset,
					usedSeats: otherSeats.get(index) ?? [],
				},
	)
	return {
		pages,
		currentPageIndex: pageIndex,
		seats: [...seats, ...[...otherSeats.values()].flat()],
	}
}

const crowdedSeatVariants: Omit<SeatFixture, 'id'>[] = [
	{
		color: '#FF9580',
		name: 'ながいなまえのひとです',
		work: 'データベーススペシャリスト試験の午後問題',
		rank: 10,
		elapsedMin: 605,
		remainingMin: 715,
	},
	{
		color: '#FFFB7F',
		name: 'たぬき',
		work: 'ひと休み',
		isBreak: true,
		rank: 10,
		elapsedMin: 131,
		remainingMin: 49,
	},
	{
		color: '#FF7FFF',
		name: 'れもん',
		work: '昼ごはん',
		isBreak: true,
		stars: 12,
	},
	{
		color: '#9DFF7F',
		name: 'そら',
		work: '数学の過去問',
		rank: 10,
		menu: true,
	},
	{
		color: '#80D0FF',
		name: 'Alexandria Featherstone',
		work: 'Reading "The Great Gatsby"',
		menu: true,
	},
	{ color: '#FFFFFF', name: 'ながいなまえのひとです', work: '' },
	{
		color: '#809EFF',
		name: 'Supercalifragilistic',
		work: 'ABCDEFGHIJKLMNOPQRSTUVWXYZ',
	},
]

/** 混雑時の見本で入室している、全部屋の合計人数 */
export const CROWDED_NUM_PEOPLE = 128

/** 基本ルームと臨時ルームを1つずつ全部開き、表示する部屋が満席の状態を作る。 */
export const createCrowdedPages = (pageIndex: number): FixturePages => {
	const pages = [
		...toPages(
			[
				...productionRooms.generalBasicRooms,
				...productionRooms.generalTemporaryRooms,
			],
			false,
		),
		...toPages(
			[
				...productionRooms.memberBasicRooms,
				...productionRooms.memberTemporaryRooms,
			],
			true,
		),
	]
	const currentPageIndex = Math.min(
		Math.max(Math.trunc(pageIndex) || 0, 0),
		pages.length - 1,
	)
	let numOtherPeople =
		CROWDED_NUM_PEOPLE - pages[currentPageIndex].roomLayout.seats.length
	const crowdedPages = pages.map((page, index) => {
		const numSeats = page.roomLayout.seats.length
		const display = index === currentPageIndex
		const numPeople = display
			? numSeats
			: Math.min(numSeats, Math.max(numOtherPeople, 0))
		if (!display) {
			numOtherPeople -= numPeople
		}
		const usedSeats = Array.from({ length: numPeople }, (_, seatIndex) =>
			createSeatFixture({
				...crowdedSeatVariants[seatIndex % crowdedSeatVariants.length],
				id: page.firstSeatId + seatIndex,
			}),
		)
		return { ...page, display, usedSeats }
	})
	return {
		pages: crowdedPages,
		currentPageIndex,
		seats: crowdedPages.flatMap(({ usedSeats }) => usedSeats),
	}
}

export const fixtureTrend: WorkNameTrend = {
	ranking: [
		{
			rank: 1,
			genre: '語学',
			count: 9,
			examples: ['英単語', 'TOEICリスニング', '韓国語'],
		},
		{
			rank: 2,
			genre: '資格試験',
			count: 7,
			examples: ['簿記2級', '統計検定', '宅建'],
		},
		{
			rank: 3,
			genre: 'プログラミング',
			count: 5,
			examples: ['コーディング', 'データベースの設計'],
		},
		{
			rank: 4,
			genre: '論文・レポート',
			count: 2,
			examples: ['卒論の執筆', 'レポート'],
		},
		{
			rank: 5,
			genre: '創作',
			count: 2,
			examples: ['イラスト制作', '動画編集'],
		},
	],
	ranked_at: Timestamp.fromMillis(0),
}

/** guideGeneral の、全部屋で座っている12人に収まる件数にした「画面の見方」用の作業トレンド。 */
export const guideTrend: WorkNameTrend = {
	ranking: [
		{
			rank: 1,
			genre: '語学',
			count: 4,
			examples: ['英単語', 'TOEICリスニング', '韓国語'],
		},
		{
			rank: 2,
			genre: '資格試験',
			count: 3,
			examples: ['簿記2級', '統計検定'],
		},
		{ rank: 3, genre: '読書', count: 2, examples: ['読書'] },
		{ rank: 4, genre: '論文・レポート', count: 1, examples: ['卒論の執筆'] },
	],
	ranked_at: Timestamp.fromMillis(0),
}

export const longNameTrend: WorkNameTrend = {
	ranking: [
		{
			rank: 1,
			genre: '大学受験・共通テスト対策',
			count: 12,
			examples: ['数学の過去問', '英語長文の音読', '古文の復習'],
		},
	],
	ranked_at: Timestamp.fromMillis(0),
}

/** ジャンル名が長く、作業例も長いときの見本。 */
export const longestGenreTrend: WorkNameTrend = {
	ranking: [
		{
			rank: 1,
			genre: '資格試験・国家試験・検定対策の勉強',
			count: 128,
			examples: ['簿記2級の仕訳問題集', '宅地建物取引士の過去問'],
		},
	],
	ranked_at: Timestamp.fromMillis(0),
}

export const emptyTrend: WorkNameTrend = {
	ranking: [],
	ranked_at: Timestamp.fromMillis(0),
}
