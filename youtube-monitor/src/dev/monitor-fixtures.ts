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

/** 一覧（menu.json）に明記された3桁の番号。架空の品。 */
export const threeDigitMenuItems: Menu[] = [
	{ code: 'sample-coffee', name: 'コーヒー', image: coffeeImage, number: 116 },
	{ code: 'sample-tea', name: '紅茶', image: teaImage, number: 117 },
]

/** 16pxまで縮めても全角9文字を超える名前（「…」で省略される）。架空の品。 */
export const overlongNameMenuItems: Menu[] = [
	{
		code: 'sample-coffee',
		name: '見本のとても長い名前のコーヒー',
		image: coffeeImage,
		number: 100,
	},
	{
		code: 'sample-tea',
		name: '見本のとても長い名前の紅茶ラテ',
		image: teaImage,
		number: 101,
	},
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
	seats: SeatFixture[]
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
	/** 雨のカフェで、メニューを注文した人が、作業中と休憩中で混ざった状態。 */
	cafeRainyBreakMenus: {
		pageIndex: 2,
		seats: [
			{
				id: 1,
				color: '#FFC880',
				name: 'さくら',
				work: '英単語',
				menu: true,
			},
			{
				id: 2,
				color: '#9DFF7F',
				name: 'そら',
				work: '数学の過去問',
				rank: 6,
				menu: true,
				isBreak: true,
			},
			{
				id: 4,
				color: '#80D0FF',
				name: 'しずく',
				work: '卒論の執筆',
				menu: true,
				isBreak: true,
			},
			{
				id: 5,
				color: '#FFFB7F',
				name: 'たぬき',
				work: 'ひと休み',
				isBreak: true,
			},
			{
				id: 7,
				color: '#D0FF80',
				name: 'ゆず',
				work: 'TOEICリスニング',
				stars: 1,
				menu: true,
				isBreak: true,
			},
			{
				id: 9,
				color: '#FFD4CC',
				name: 'ながいなまえのひとです',
				work: '',
				menu: true,
				isBreak: true,
			},
			{
				id: 11,
				color: '#FFFFFF',
				name: 'ことり',
				work: '',
				menu: true,
			},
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
	/** 冬の夜カフェ。作業中・休憩中・メニュー・長い文字が、空席をはさんで混ざった状態。 */
	cafeWinterNight: {
		pageIndex: 7,
		seats: [
			{ id: 1, color: '#FFC880', name: 'さくら', work: '英単語', menu: true },
			{
				id: 2,
				color: '#80D0FF',
				name: 'ながいなまえのひとです',
				work: 'データベーススペシャリスト試験の午後問題',
				rank: 8,
			},
			{ id: 4, color: '#9DFF7F', name: 'そら', work: '数学の過去問' },
			{
				id: 5,
				color: '#FFFB7F',
				name: 'たぬき',
				work: 'ひと休み',
				isBreak: true,
			},
			{ id: 6, color: '#FF7FFF', name: 'れもん', work: '', stars: 2 },
			{ id: 7, color: '#C880FF', name: 'みかん', work: '読書', menu: true },
			{ id: 8, color: '#80FFFB', name: 'かえで', work: '日記' },
			{ id: 9, color: '#FFD4CC', name: 'こむぎ', work: 'レポート作成' },
			{ id: 10, color: '#D0FF80', name: 'ゆず', work: 'TOEICリスニング' },
			{ id: 12, color: '#FF9580', name: 'ほたる', work: 'プレゼン資料作成' },
			{ id: 14, color: '#809EFF', name: 'ペンギン', work: '資格試験の勉強' },
			{ id: 15, color: '#FFFFFF', name: 'くじら', work: '読書' },
		],
	},
	/** クリスマスの列車。作業中・休憩中・メニュー・長い文字が、空席をはさんで混ざった状態。 */
	christmasTrain: {
		pageIndex: 4,
		seats: [
			{ id: 1, color: '#FFC880', name: 'はる', work: '読書', menu: true },
			{ id: 2, color: '#80D0FF', name: 'みずき', work: '英語', rank: 5 },
			{
				id: 4,
				color: '#9DFF7F',
				name: 'ながいなまえのひとです',
				work: 'データベーススペシャリスト試験の午後問題',
			},
			{
				id: 5,
				color: '#FFFB7F',
				name: 'こはる',
				work: 'ひと休み',
				isBreak: true,
			},
			{ id: 7, color: '#FF7FFF', name: 'あおい', work: 'レポート', stars: 2 },
			{ id: 8, color: '#C880FF', name: 'つむぎ', work: '資格勉強', menu: true },
			{ id: 9, color: '#80FFFB', name: 'しおり', work: '執筆' },
			{ id: 10, color: '#FFD4CC', name: 'ゆき', work: '' },
			{ id: 12, color: '#FF9580', name: 'れん', work: 'デザイン' },
		],
	},
	/** 書斎（メンバー） */
	bookOffice: {
		pageIndex: 8,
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
				menu: true,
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
	const { pageIndex, seats: seatFixtures } = fixtureRooms[roomName]
	const seats = seatFixtures.map(createSeatFixture)
	const pages = [
		...toPages(productionRooms.generalBasicRooms, false),
		...toPages(productionRooms.memberBasicRooms, true),
	].map((page, index) =>
		index === pageIndex
			? { ...page, display: true, firstSeatId: 1, usedSeats: seats }
			: // 表示する部屋の番号を 1 から始めるため、表示しない部屋は番号が重ならない位置へずらす。
				{ ...page, firstSeatId: page.firstSeatId + 1000 },
	)
	return { pages, currentPageIndex: pageIndex, seats }
}

/** 席を選ぶ順。少人数のときも、部屋の奥と手前に離れて座らせる。 */
const firstOccupiedSeatIds = [2, 3]

/** 本番の構成で、メンバー限定ルームに使う部屋か。登録されている定義そのものを渡す。 */
export const isMemberRoom = (roomLayout: RoomLayout): boolean =>
	[
		...productionRooms.memberBasicRooms,
		...productionRooms.memberTemporaryRooms,
	].includes(roomLayout)

/** roomLayout だけを開き、numPeople 人がいる状態を作る。席数を超える人数を渡すと満席になる。 */
export const createOccupancyPages = (
	roomLayout: RoomLayout,
	memberOnly: boolean,
	numPeople: number,
): FixturePages => {
	const seatIds = roomLayout.seats.map(({ id }) => id)
	const people = fixtureRooms.chabio2.seats
	const seats = [...new Set([...firstOccupiedSeatIds, ...seatIds])]
		.filter((id) => seatIds.includes(id))
		.slice(0, Math.max(0, numPeople))
		.map((id, index) =>
			createSeatFixture({ ...people[index % people.length], id }),
		)
	const [page] = toPages([roomLayout], memberOnly)
	return {
		pages: [{ ...page, display: true, usedSeats: seats }],
		currentPageIndex: 0,
		seats,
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
