import { act, fireEvent, render, screen } from '@testing-library/react'
import { Timestamp } from 'firebase/firestore'
import { MonitorPaletteFrame } from '../dev/monitor-palette-frame'
import { FixedMinuteOfDayContext } from '../hooks/use-minute-of-day'
import { LIGHT_WAIT_LIMIT_MS } from '../hooks/use-scene-images'
import { toMinuteOfDay } from '../lib/daylight'
import {
	IMAGE_RETRY_DELAY_MS,
	MAX_LOCAL_IMAGE_RETRY_DELAY_MS,
} from '../lib/image-retry'
import { monitorPalettes } from '../lib/monitor-palette'
import { ROOM_NIGHT_LIGHT } from '../lib/room-night-light'
import { roomRegistry } from '../rooms/room-registry'
import { monitorColorProperty } from '../styles/MonitorPalette.styles'
import type { Seat } from '../types/api'
import type { ClockTime, RoomLayout } from '../types/room-layout'
import RoomPages from './RoomPages'
import type { LayoutPageProps } from './SeatsPage'

type SeatBoxProps = {
	globalSeatId: number
	seatPosition: { x: number; y: number }
}

vi.mock('./SeatBox', () => ({
	default: ({ globalSeatId, seatPosition }: SeatBoxProps) => (
		<div data-testid={`seat-${globalSeatId}`}>
			{seatPosition.x},{seatPosition.y}
		</div>
	),
}))
vi.mock('./BottomBar', () => ({ default: () => null }))

const light = (seatId: number, kind: 'warm' | 'light', room: string) => ({
	seat_id: seatId,
	kind,
	image: `/images/rooms/${room}/${kind}-${seatId}.avif`,
	x: 152,
	y: 100,
	width: 760,
	height: 500,
})

const url = (name: string, room = 'a') => `/images/rooms/${room}/${name}.avif`

/** 従来の1枚絵（floor_image）だけの部屋 */
const createPlainRoom = (name: string): RoomLayout => ({
	floor_image: url('floor', name),
	font_size_ratio: 1,
	room_shape: { width: 1520, height: 1000 },
	seat_shape: { width: 140, height: 100 },
	partition_shapes: [],
	seats: [
		{ id: 1, x: 0, y: 0, rotate: 0 },
		{ id: 2, x: 200, y: 0, rotate: 0 },
	],
	partitions: [],
})

const createRoom = (name: string): RoomLayout => ({
	...createPlainRoom(name),
	scene: {
		frames: [
			{ at: '04:40', image: url('night-off', name) },
			{ at: '10:30', image: url('day', name) },
			{ at: '17:15', image: url('1715', name) },
			{ at: '18:15', image: url('1815', name) },
			{ at: '19:30', image: url('night-off', name) },
		],
		lamps: { on: ['17:00', '18:30'], off: ['05:00', '06:30'] },
		seat_lights: [
			light(1, 'light', name),
			light(2, 'warm', name),
			light(2, 'light', name),
		],
		seats: [
			{ id: 1, x: 152, y: 100, rotate: 0 },
			{ id: 2, x: 760, y: 500, rotate: 0 },
		],
	},
})

const seat = (seatId: number, state: Seat['state'] = 'work'): Seat => ({
	seat_id: seatId,
	user_id: `user-${seatId}`,
	user_display_name: `利用者${seatId}`,
	work_name: '',
	entered_at: Timestamp.fromMillis(0),
	until: Timestamp.fromMillis(3_600_000),
	appearance: {
		schema_version: 2,
		top_bar_color: '#000000',
		num_stars: 0,
	},
	menu_code: '',
	state,
	current_state_started_at: Timestamp.fromMillis(0),
	current_state_until: Timestamp.fromMillis(3_600_000),
	cumulative_work_sec: 0,
	daily_cumulative_work_sec: 0,
	user_profile_image_url: '',
})

/** 画面の配色。昼は透明な色や同じ色があり見分けられないため、時刻によらず夜の配色にする。 */
const { surfaces } = monitorPalettes.night

type ScreenOptions = {
	/** 日本時間の「HH:MM」。now は時刻を固定せず、本番と同じ時計を使う。 */
	time?: ClockTime | 'now'
	rooms?: RoomLayout[]
	currentPageIndex?: number
	seats?: Seat[]
	/** メンバー席として出すか。灯りが人に合わせて変わるのはメンバー席だけなので、既定は true。 */
	memberOnly?: boolean
}

/** 部屋を並べた画面。席の番号は部屋をまたいで続く。 */
const monitor = ({
	time = '22:00',
	rooms = [createRoom('a')],
	currentPageIndex = 0,
	seats = [],
	memberOnly = true,
}: ScreenOptions) => {
	let firstSeatId = 1
	const pages = rooms.map((roomLayout, index): LayoutPageProps => {
		const first = firstSeatId
		firstSeatId += roomLayout.seats.length
		const next = firstSeatId
		return {
			roomLayout,
			firstSeatId: first,
			usedSeats: seats.filter(
				({ seat_id }) => first <= seat_id && seat_id < next,
			),
			display: index === currentPageIndex,
			memberOnly,
			menuImageMap: new Map(),
		}
	})
	return (
		<FixedMinuteOfDayContext.Provider
			value={time === 'now' ? undefined : toMinuteOfDay(time)}
		>
			<MonitorPaletteFrame timeTheme="night" textTone="light">
				<RoomPages
					pages={pages}
					currentPageIndex={currentPageIndex}
					seats={seats}
					workNameTrend={{ ranking: [], ranked_at: Timestamp.fromMillis(0) }}
					menuImageMap={new Map()}
				/>
			</MonitorPaletteFrame>
		</FixedMinuteOfDayContext.Provider>
	)
}

const litKinds = (seatId: number) =>
	screen
		.queryAllByTestId(`seat-light-${seatId}`)
		.filter((image) => image.dataset.lit === 'true')
		.map((image) => image.dataset.kind)

/** 画像の URL から、サーバーの名前を除いた部分 */
const sourceOf = (image: HTMLImageElement) =>
	image.src.replace(window.location.origin, '')

const images = (container: HTMLElement) =>
	[...container.querySelectorAll('img')].map(sourceOf)

const image = (container: HTMLElement, src: string) => {
	const found = [...container.querySelectorAll('img')].find(
		(element) => sourceOf(element) === src,
	)
	if (!found) {
		throw new Error(`image not found: ${src}`)
	}
	return found
}

const NIGHT_OFF = '/images/rooms/a/night-off.avif'
const LIGHT_1 = '/images/rooms/a/light-1.avif'

/** next/image は画像の展開を待ってから読み込み完了を伝えるため、その分も進める。 */
const load = (container: HTMLElement, ...sources: string[]) =>
	act(async () => {
		for (const src of sources) {
			fireEvent.load(image(container, src))
		}
	})

const advance = (ms: number) =>
	act(async () => {
		await vi.advanceTimersByTimeAsync(ms)
	})

/** 見えている部屋の絵と、その濃さ。下に敷いた順に並べる。 */
const visibleBackgrounds = () => {
	const scene = screen.getByTestId('scene')
	return scene.style.visibility === 'visible'
		? [...scene.querySelectorAll<HTMLImageElement>(':scope > img')]
				.map((element) => [
					sourceOf(element),
					Number(Number(element.style.opacity).toFixed(2)),
				])
				.filter(([, opacity]) => opacity !== 0)
		: []
}

/** 従来の1枚絵に時間帯の色を重ねる要素の数 */
const countRoomShades = (container: HTMLElement) =>
	[...container.querySelectorAll('div')].filter(
		(element) =>
			getComputedStyle(element).backgroundColor === surfaces.roomShade,
	).length

/** 部屋の絵と、灯りより目立たない空席の色は、必ず一緒に出す。 */
const expectRoomShown = (isShown: boolean) => {
	expect(visibleBackgrounds().length > 0).toBe(isShown)
	expect(
		getComputedStyle(screen.getByTestId('scene-room')).getPropertyValue(
			monitorColorProperty('vacantCard'),
		),
	).toBe(isShown ? surfaces.sceneVacantCard : surfaces.vacantCard)
}

describe('seat lights and loading', () => {
	beforeEach(() => {
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
	})

	afterEach(() => {
		vi.restoreAllMocks()
		vi.useRealTimers()
	})

	test('lights only occupied member seats and puts the light out when the person leaves', () => {
		const view = render(monitor({ seats: [seat(2)] }))
		expect(litKinds(1)).toEqual([])
		expect(litKinds(2)).toEqual(['warm', 'light'])

		view.rerender(monitor({ seats: [seat(1)] }))
		expect(litKinds(1)).toEqual(['light'])
		expect(litKinds(2)).toEqual([])
	})

	test('keeps the light on during a break', () => {
		render(monitor({ seats: [seat(2, 'break')] }))
		expect(litKinds(2)).toEqual(['warm', 'light'])
	})

	test('lights an occupied seat fully and leaves a vacant seat unlit at night', async () => {
		const lightsOf = (seatId: number) =>
			screen
				.getAllByTestId(`seat-light-${seatId}`)
				.map((light) => [
					light.dataset.kind,
					Number(getComputedStyle(light).opacity),
				])
		const view = render(monitor({ seats: [seat(1)] }))
		await load(
			view.container,
			NIGHT_OFF,
			LIGHT_1,
			url('warm-2'),
			url('light-2'),
		)
		expect(lightsOf(1)).toEqual([['light', 1]])
		expect(lightsOf(2)).toEqual([
			['warm', 0],
			['light', 0],
		])

		view.rerender(monitor({ seats: [seat(2)] }))
		expect(lightsOf(1)).toEqual([['light', 0]])
		expect(lightsOf(2)).toEqual([
			['warm', 1],
			['light', 1],
		])
	})

	test('keeps every general seat lit at night, whether or not people are there', async () => {
		const general = (seats: Seat[]) => monitor({ memberOnly: false, seats })
		const { container, rerender } = render(general([]))
		await load(container, NIGHT_OFF, LIGHT_1, url('warm-2'), url('light-2'))
		const lights = [LIGHT_1, url('warm-2'), url('light-2')].map((src) =>
			image(container, src),
		)
		const htmlOf = () => lights.map(({ outerHTML }) => outerHTML)
		const before = htmlOf()
		for (const light of lights) {
			expect(getComputedStyle(light).opacity).toBe('1')
		}

		// 入室・休憩・席の入れ替わり・退室のどれでも、灯りの要素は何も変わらない。
		for (const seats of [[seat(1)], [seat(1, 'break')], [seat(2)], []]) {
			rerender(general(seats))
			expect(htmlOf()).toEqual(before)
		}
	})

	test('keeps every seat lit in general rooms whose seat numbers do not start at 1', () => {
		render(
			monitor({
				rooms: [createPlainRoom('a'), createRoom('b')],
				currentPageIndex: 1,
				seats: [seat(4)],
				memberOnly: false,
			}),
		)
		expect(litKinds(1)).toEqual(['light'])
		expect(litKinds(2)).toEqual(['warm', 'light'])
	})

	test('waits for the lights of vacant general seats, and loads them first', async () => {
		const { container } = render(monitor({ memberOnly: false }))
		for (const src of [LIGHT_1, url('warm-2'), url('light-2')]) {
			expect(image(container, src)).toHaveAttribute('fetchpriority', 'high')
		}
		await load(container, NIGHT_OFF, LIGHT_1, url('warm-2'))
		expectRoomShown(false)

		await load(container, url('light-2'))
		expectRoomShown(true)
	})

	test('shows a general room at the limit without the lights that are late or broken', async () => {
		vi.useFakeTimers()
		const { container } = render(monitor({ memberOnly: false }))
		await load(container, NIGHT_OFF, url('warm-2'))
		fireEvent.error(image(container, LIGHT_1))
		await advance(LIGHT_WAIT_LIMIT_MS - 1)
		expectRoomShown(false)

		await advance(1)
		expectRoomShown(true)
		expect(litKinds(1)).toEqual([])
		expect(litKinds(2)).toEqual(['warm'])

		await advance(IMAGE_RETRY_DELAY_MS)
		await load(container, LIGHT_1, url('light-2'))
		expect(litKinds(1)).toEqual(['light'])
		expect(litKinds(2)).toEqual(['warm', 'light'])
	})

	describe.each(
		Object.entries(roomRegistry).flatMap(([id, { layout }]) =>
			'scene' in layout ? [{ id, layout: layout as RoomLayout }] : [],
		),
	)('$id with one person', ({ layout }) => {
		const occupied = layout.seats[1].id
		test.each([
			{ name: 'general', memberOnly: false, lit: layout.seats },
			{ name: 'member', memberOnly: true, lit: [{ id: occupied }] },
		])('lights the seats of a $name room', ({ memberOnly, lit }) => {
			render(monitor({ rooms: [layout], memberOnly, seats: [seat(occupied)] }))
			expect(
				layout.seats
					.filter(({ id }) => litKinds(id).length > 0)
					.map(({ id }) => id),
			).toEqual(lit.map(({ id }) => id))
		})
	})

	test('matches people to lights in rooms whose seat numbers do not start at 1', () => {
		render(
			monitor({
				rooms: [createPlainRoom('a'), createRoom('b')],
				currentPageIndex: 1,
				seats: [seat(1), seat(4)],
			}),
		)
		expect(litKinds(1)).toEqual([])
		expect(litKinds(2)).toEqual(['warm', 'light'])
	})

	test('places each light at its position in the room', () => {
		render(monitor({}))
		expect(screen.getByTestId('seat-light-1')).toHaveStyle({
			left: '10%',
			top: '10%',
			width: '50%',
			height: '50%',
		})
	})

	test('loads only the displayed room and the next one', () => {
		const rooms = ['a', 'b', 'c', 'd'].map(createRoom)
		const nightRooms = (container: HTMLElement) =>
			images(container).filter((src) => src.includes('night-off'))
		const view = render(monitor({ rooms }))
		expect(nightRooms(view.container)).toEqual([
			'/images/rooms/a/night-off.avif',
			'/images/rooms/b/night-off.avif',
		])

		view.rerender(monitor({ rooms, currentPageIndex: 3 }))
		expect(nightRooms(view.container)).toEqual([
			'/images/rooms/a/night-off.avif',
			'/images/rooms/d/night-off.avif',
		])
	})

	test('shows the night and the lights of a preloaded room as soon as the page changes', async () => {
		const rooms = [createRoom('a'), createRoom('b')]
		const seats = [seat(3)]
		const nightOff = '/images/rooms/b/night-off.avif'
		const light = '/images/rooms/b/light-1.avif'
		const view = render(monitor({ rooms, seats }))
		await load(view.container, nightOff, light)
		const preloaded = image(view.container, light)
		expect(preloaded).not.toBeVisible()

		view.rerender(monitor({ rooms, seats, currentPageIndex: 1 }))
		expect(image(view.container, nightOff)).toBeVisible()
		expect(image(view.container, light)).toBe(preloaded)
		expect(preloaded).toBeVisible()
		expect(preloaded).toHaveAttribute('data-lit', 'true')
	})

	test('shows the room, the lights and the vacant seats of the night together', async () => {
		const { container } = render(monitor({ seats: [seat(1)] }))
		expectRoomShown(false)

		await load(container, NIGHT_OFF)
		expectRoomShown(false)

		await load(container, LIGHT_1)
		expectRoomShown(true)
		expect(litKinds(1)).toEqual(['light'])
	})

	test('waits for the light of a person who enters before the night room is shown', async () => {
		const { container, rerender } = render(monitor({ seats: [seat(1)] }))
		await load(container, NIGHT_OFF)
		rerender(monitor({ seats: [seat(2)] }))
		await load(container, LIGHT_1)
		expectRoomShown(false)

		await load(
			container,
			'/images/rooms/a/warm-2.avif',
			'/images/rooms/a/light-2.avif',
		)
		expectRoomShown(true)
	})

	test('keeps the night room while the light of a newcomer is loading, then lights it', async () => {
		const { container, rerender } = render(monitor({}))
		await load(container, NIGHT_OFF)
		expectRoomShown(true)

		rerender(monitor({ seats: [seat(1)] }))
		expectRoomShown(true)
		expect(litKinds(1)).toEqual([])

		await load(container, LIGHT_1)
		expect(litKinds(1)).toEqual(['light'])
		expect(screen.getByTestId('seat-light-1')).toHaveAttribute(
			'data-animated',
			'true',
		)
	})

	test('stops waiting for a late light at the limit, then lights it when it arrives', async () => {
		vi.useFakeTimers()
		const { container } = render(monitor({ seats: [seat(1)] }))
		await load(container, NIGHT_OFF)
		await advance(LIGHT_WAIT_LIMIT_MS - 1)
		expectRoomShown(false)

		await advance(1)
		expectRoomShown(true)
		expect(litKinds(1)).toEqual([])

		await load(container, LIGHT_1)
		expect(litKinds(1)).toEqual(['light'])
		expect(screen.getByTestId('seat-light-1')).toHaveAttribute(
			'data-animated',
			'true',
		)
	})

	test('keeps loading a slow night room and shows it when it arrives', async () => {
		vi.useFakeTimers()
		const { container } = render(monitor({ seats: [seat(1)] }))
		const nightRoom = image(container, NIGHT_OFF)
		await load(container, LIGHT_1)
		await advance(LIGHT_WAIT_LIMIT_MS * 10)
		expectRoomShown(false)
		expect(image(container, NIGHT_OFF)).toBe(nightRoom)

		await load(container, NIGHT_OFF)
		expectRoomShown(true)
		expect(image(container, NIGHT_OFF)).toBe(nightRoom)
		expect(litKinds(1)).toEqual(['light'])
	})

	test('shows the night room without a light when both are late, then lights it', async () => {
		vi.useFakeTimers()
		const { container } = render(monitor({ seats: [seat(1)] }))
		await advance(LIGHT_WAIT_LIMIT_MS)
		expectRoomShown(false)

		await load(container, NIGHT_OFF)
		expectRoomShown(true)
		expect(litKinds(1)).toEqual([])

		await load(container, LIGHT_1)
		expect(litKinds(1)).toEqual(['light'])
	})

	test('leaves out only the light that cannot be loaded and lights it once it can', async () => {
		vi.useFakeTimers()
		const { container } = render(monitor({ seats: [seat(1), seat(2)] }))
		await load(
			container,
			NIGHT_OFF,
			'/images/rooms/a/warm-2.avif',
			'/images/rooms/a/light-2.avif',
		)
		fireEvent.error(image(container, LIGHT_1))
		expectRoomShown(true)
		expect(litKinds(1)).toEqual([])
		expect(litKinds(2)).toEqual(['warm', 'light'])

		await advance(IMAGE_RETRY_DELAY_MS)
		await load(container, LIGHT_1)
		expect(litKinds(1)).toEqual(['light'])
	})

	test('retries less and less often, and stops when the room is no longer needed', async () => {
		vi.useFakeTimers()
		const { container, rerender } = render(monitor({}))
		await load(
			container,
			LIGHT_1,
			'/images/rooms/a/warm-2.avif',
			'/images/rooms/a/light-2.avif',
		)
		fireEvent.error(image(container, NIGHT_OFF))
		await advance(IMAGE_RETRY_DELAY_MS)
		fireEvent.error(image(container, NIGHT_OFF))
		await advance(IMAGE_RETRY_DELAY_MS)
		expect(images(container)).not.toContain(NIGHT_OFF)
		await advance(IMAGE_RETRY_DELAY_MS)
		expect(images(container)).toContain(NIGHT_OFF)

		fireEvent.error(image(container, NIGHT_OFF))
		expect(vi.getTimerCount()).toBe(1)
		rerender(monitor({ rooms: [createPlainRoom('a')] }))
		expect(vi.getTimerCount()).toBe(0)
	})

	test('opens a scene image that keeps failing every 30 seconds, and logs it only once', async () => {
		vi.useFakeTimers()
		const consoleError = vi
			.spyOn(console, 'error')
			.mockImplementation(() => undefined)
		const { container } = render(monitor({}))
		for (let i = 0; i < 10; i++) {
			fireEvent.error(image(container, NIGHT_OFF))
			await advance(MAX_LOCAL_IMAGE_RETRY_DELAY_MS)
		}
		const count = () =>
			consoleError.mock.calls.filter(([message]) =>
				String(message).endsWith(NIGHT_OFF),
			).length
		expect(count()).toBe(1)

		fireEvent.error(image(container, NIGHT_OFF))
		await advance(MAX_LOCAL_IMAGE_RETRY_DELAY_MS - 1)
		expect(images(container)).not.toContain(NIGHT_OFF)
		await advance(1)
		expect(images(container)).toContain(NIGHT_OFF)
	})

	test('starts the retries over only after the image is loaded, not when the pages go around', async () => {
		vi.useFakeTimers()
		const rooms = ['a', 'b', 'c'].map(createRoom)
		const { container, rerender } = render(monitor({ rooms }))
		const show = (currentPageIndex: number) =>
			rerender(monitor({ rooms, currentPageIndex }))
		const isOpen = () => images(container).includes(NIGHT_OFF)

		fireEvent.error(image(container, NIGHT_OFF))
		await advance(IMAGE_RETRY_DELAY_MS)
		// 2回目の失敗。次に読み込んでよいのは、最初の間隔の2倍が過ぎてから。
		fireEvent.error(image(container, NIGHT_OFF))
		show(1)
		await advance(IMAGE_RETRY_DELAY_MS)
		show(0)
		expect(isOpen()).toBe(false)
		// 待っている間も、読み込めないと分かっているので代わりの絵を開く。
		expect(images(container)).toContain(url('1815'))
		await advance(IMAGE_RETRY_DELAY_MS - 1)
		expect(isOpen()).toBe(false)
		await advance(1)
		expect(isOpen()).toBe(true)

		// 3回目の失敗。見えていない間に間隔が過ぎたら、戻ったときにすぐ読み込む。
		fireEvent.error(image(container, NIGHT_OFF))
		show(1)
		await advance(IMAGE_RETRY_DELAY_MS * 4)
		show(0)
		expect(isOpen()).toBe(true)

		await load(container, NIGHT_OFF)
		show(1)
		show(0)
		fireEvent.error(image(container, NIGHT_OFF))
		await advance(IMAGE_RETRY_DELAY_MS)
		expect(isOpen()).toBe(true)
	})

	test('runs the clock only in the displayed room and the next one', async () => {
		vi.useFakeTimers()
		// 日本時間の12:00
		vi.setSystemTime(new Date('2026-08-01T03:00:00Z'))
		const rooms = ['a', 'b', 'c'].map(createRoom)
		const { container, rerender } = render(monitor({ rooms, time: 'now' }))
		await advance(LIGHT_WAIT_LIMIT_MS)
		expect(vi.getTimerCount()).toBe(2)

		// 日本時間の22:00。止まっていた部屋も、先読みが始まると今の時刻の絵を使う。
		vi.setSystemTime(new Date('2026-08-01T13:00:00Z'))
		rerender(monitor({ rooms, time: 'now', currentPageIndex: 1 }))
		expect(images(container).filter((src) => src.includes('/c/'))).toEqual([
			url('night-off', 'c'),
			url('light-1', 'c'),
			url('warm-2', 'c'),
			url('light-2', 'c'),
		])
	})

	test('adds nothing to rooms without a scene', () => {
		vi.useFakeTimers()
		// 時計がどの部品へ移っても気づけるよう、時刻は固定しない。
		const { container } = render(
			monitor({
				rooms: [createPlainRoom('a')],
				seats: [seat(1)],
				time: 'now',
			}),
		)
		expect(images(container)).toHaveLength(1)
		expect(images(container)[0]).toContain(encodeURIComponent(url('floor')))
		expect(countRoomShades(container)).toBe(1)
		expect(screen.queryByTestId('scene-room')).not.toBeInTheDocument()
		expect(screen.getByTestId('seat-2')).toHaveTextContent(/^13\.\d+,0$/)
		expect(vi.getTimerCount()).toBe(0)
	})

	test('uses the images and seat positions of the scene instead of those of the room', () => {
		const { container } = render(monitor({}))
		expect(screen.getByTestId('seat-1')).toHaveTextContent('10,10')
		expect(screen.getByTestId('seat-2')).toHaveTextContent('50,50')
		expect(images(container).filter((src) => src.includes('floor'))).toEqual([])
		expect(countRoomShades(container)).toBe(0)
	})
})

describe('images through the day', () => {
	beforeEach(() => {
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
	})

	afterEach(() => {
		vi.restoreAllMocks()
		vi.useRealTimers()
	})

	test('shows nothing until both images of the time are loaded, then mixes them', async () => {
		const { container } = render(monitor({ time: '17:45' }))
		await load(container, url('1715'))
		expect(visibleBackgrounds()).toEqual([])
		expect(images(container)).not.toContain(url('day'))

		await load(container, url('1815'))
		expect(visibleBackgrounds()).toEqual([
			[url('1715'), 1],
			[url('1815'), 0.5],
		])
	})

	test('opens the next image shortly before it is used, and closes the one that is over', async () => {
		const { container, rerender } = render(monitor({ time: '17:09' }))
		await load(container, url('day'), url('1715'))
		const backgrounds = () =>
			images(container).filter((src) => !/light|warm/.test(src))
		expect(backgrounds()).toEqual([url('day'), url('1715')])

		rerender(monitor({ time: '17:10' }))
		expect(backgrounds()).toEqual([url('day'), url('1715'), url('1815')])

		await load(container, url('1815'))
		rerender(monitor({ time: '17:16' }))
		expect(backgrounds()).toEqual([url('1715'), url('1815')])
		expect(visibleBackgrounds()).toEqual([
			[url('1715'), 1],
			[url('1815'), 0.02],
		])
	})

	test.each<[ClockTime, ClockTime, string[]]>([
		['12:00', '22:00', ['night-off']],
		['22:00', '12:00', ['day', '1715']],
	])(
		'keeps the current images when the clock jumps from %s to %s, until the new ones are loaded',
		async (from, to, next) => {
			const { container, rerender } = render(monitor({ time: from }))
			await load(
				container,
				...images(container).filter(
					(src) => !src.includes('light') && !src.includes('warm'),
				),
			)
			const before = visibleBackgrounds()
			expect(before).not.toEqual([])

			rerender(monitor({ time: to }))
			expect(visibleBackgrounds()).toEqual(before)

			await load(container, ...next.map((name) => url(name)))
			expect(visibleBackgrounds().map(([src]) => src)).toEqual(
				next.map((name) => url(name)),
			)
		},
	)

	test('keeps following the time when the clock returns before the new images are loaded', async () => {
		const { container, rerender } = render(monitor({ time: '12:00' }))
		await load(container, url('day'), url('1715'))
		rerender(monitor({ time: '22:00' }))
		rerender(monitor({ time: '13:00' }))

		expect(visibleBackgrounds()).toEqual([
			[url('day'), 1],
			[url('1715'), 0.37],
		])
	})

	test('keeps the lights on until the images of the new time replace the night', async () => {
		const seats = [seat(1)]
		const { container, rerender } = render(monitor({ seats, time: '22:00' }))
		await load(container, NIGHT_OFF, LIGHT_1)

		rerender(monitor({ seats, time: '12:00' }))
		expect(visibleBackgrounds()).toEqual([[NIGHT_OFF, 1]])
		expect(litKinds(1)).toEqual(['light'])

		await load(container, url('day'), url('1715'))
		expect(images(container)).not.toContain(LIGHT_1)
	})

	test('keeps the same image across midnight', async () => {
		const { container, rerender } = render(monitor({ time: '23:59' }))
		await load(container, NIGHT_OFF)
		const night = image(container, NIGHT_OFF)

		rerender(monitor({ time: '00:00' }))
		expect(image(container, NIGHT_OFF)).toBe(night)
		expect(visibleBackgrounds()).toEqual([[NIGHT_OFF, 1]])
	})

	test('neither shows nor loads the seat lights by day', async () => {
		const seats = [seat(1)]
		const { container, rerender } = render(monitor({ seats, time: '16:50' }))
		await load(container, url('day'), url('1715'))
		expect(images(container)).not.toContain(LIGHT_1)

		rerender(monitor({ seats, time: '16:56' }))
		expect(images(container)).toContain(LIGHT_1)
		expect(image(container, LIGHT_1)).not.toBeVisible()
	})

	test('neither shows nor loads the lights of general seats by day', async () => {
		const { container } = render(
			monitor({ time: '12:00', seats: [seat(1)], memberOnly: false }),
		)
		await load(container, url('day'), url('1715'))
		expectRoomShown(true)
		expect(images(container)).toEqual([url('day'), url('1715')])
	})

	test('dims all lights together, without touching the light of each seat', async () => {
		const seats = [seat(1)]
		const { container, rerender } = render(monitor({ seats, time: '17:45' }))
		await load(container, url('1715'), url('1815'), LIGHT_1)
		expect(screen.getByTestId('lamps')).toHaveStyle({ opacity: '0.5' })
		expect(litKinds(1)).toEqual(['light'])
		expect(litKinds(2)).toEqual([])
		const light = image(container, LIGHT_1)
		const before = light.outerHTML

		rerender(monitor({ seats, time: '18:00' }))
		expect(Number(screen.getByTestId('lamps').style.opacity)).toBeGreaterThan(
			0.5,
		)
		expect(image(container, LIGHT_1)).toBe(light)
		expect(light.outerHTML).toBe(before)

		rerender(monitor({ seats, time: '18:15' }))
		await load(container, NIGHT_OFF)
		rerender(monitor({ seats, time: '18:31' }))
		expect(screen.getByTestId('lamps').style.opacity).toBe('')
		expect(image(container, LIGHT_1)).toBe(light)
		expect(light.outerHTML).toBe(before)
	})

	test('adds the weak light of the whole room at night, following the lights of the seats', async () => {
		const nightLight = () => screen.getByTestId('room-night-light')
		const rooms = [{ ...createRoom('a'), night_light: true }]
		const { container, rerender } = render(monitor({ rooms, time: '22:00' }))
		await load(container, NIGHT_OFF)
		expect(nightLight()).toBeVisible()
		expect(Number(nightLight().style.opacity)).toBe(ROOM_NIGHT_LIGHT.level)
		expect(getComputedStyle(nightLight()).backgroundColor).toBe(
			'rgb(64, 40, 16)',
		)
		// 絵の明るさに比例して明るくする。normal や screen では暗い所が白っぽく浮く。
		expect(
			getComputedStyle(nightLight()).getPropertyValue('mix-blend-mode'),
		).toBe('color-dodge')
		// opacity を付けた灯りの層の中では絵と混ざらないため、部屋の絵と同じ層に置く。
		expect(nightLight().parentElement).toBe(screen.getByTestId('scene'))
		expect(screen.getByTestId('lamps')).not.toContainElement(nightLight())

		rerender(monitor({ rooms, time: '17:45' }))
		await load(container, url('1715'), url('1815'))
		expect(Number(nightLight().style.opacity)).toBeCloseTo(
			ROOM_NIGHT_LIGHT.level * 0.5,
		)

		rerender(monitor({ rooms, time: '12:00' }))
		await load(container, url('day'))
		expect(nightLight()).not.toBeVisible()
	})

	test('adds no light of the whole room to rooms that do not ask for it', async () => {
		const { container } = render(monitor({ time: '22:00' }))
		await load(container, NIGHT_OFF)
		expect(visibleBackgrounds()).toEqual([[NIGHT_OFF, 1]])
		expect(screen.queryByTestId('room-night-light')).toBeNull()
	})

	const fail = (container: HTMLElement, ...sources: string[]) => {
		for (const src of sources) {
			fireEvent.error(image(container, src))
		}
	}

	test('shows the other image of the time alone while one cannot be loaded, then mixes them again', async () => {
		vi.useFakeTimers()
		const { container } = render(monitor({ time: '12:00' }))
		fail(container, url('day'))
		expect(visibleBackgrounds()).toEqual([])

		await load(container, url('1715'))
		expect(visibleBackgrounds()).toEqual([[url('1715'), 1]])

		await advance(IMAGE_RETRY_DELAY_MS)
		expect(visibleBackgrounds()).toEqual([[url('1715'), 1]])
		await load(container, url('day'))
		expect(visibleBackgrounds()).toEqual([
			[url('day'), 1],
			[url('1715'), 0.22],
		])
	})

	test('keeps the current images until a substitute is loaded', async () => {
		vi.useFakeTimers()
		const { container, rerender } = render(monitor({ time: '22:00' }))
		await load(container, NIGHT_OFF)

		rerender(monitor({ time: '12:00' }))
		fail(container, url('day'))
		expect(visibleBackgrounds()).toEqual([[NIGHT_OFF, 1]])
		fail(container, url('1715'))
		expect(visibleBackgrounds()).toEqual([[NIGHT_OFF, 1]])

		await advance(IMAGE_RETRY_DELAY_MS)
		await load(container, url('1715'))
		expect(visibleBackgrounds()).toEqual([[url('1715'), 1]])
	})

	test.each<[ClockTime, string, string]>([
		['17:30', 'day', 'night-off'],
		['17:30', 'night-off', 'day'],
	])(
		'uses the images before and after when neither image of %s can be loaded: %s',
		async (time, loaded, failed) => {
			vi.useFakeTimers()
			const { container } = render(monitor({ time }))
			expect(images(container)).not.toContain(url(loaded))
			fail(container, url('1715'), url('1815'))
			fail(container, url(failed))
			expect(visibleBackgrounds()).toEqual([])

			await load(container, url(loaded))
			expect(visibleBackgrounds()).toEqual([[url(loaded), 1]])

			await advance(IMAGE_RETRY_DELAY_MS)
			await load(container, url('1715'), url('1815'))
			expect(visibleBackgrounds().map(([src]) => src)).toEqual([
				url('1715'),
				url('1815'),
			])
		},
	)

	test('shows a plain room when no image can be loaded, and retries less and less often', async () => {
		vi.useFakeTimers()
		const { container } = render(monitor({ time: '12:00' }))
		const all = [url('day'), url('1715'), NIGHT_OFF, url('1815')]
		fail(container, url('day'), url('1715'))
		fail(container, NIGHT_OFF, url('1815'))
		expect(visibleBackgrounds()).toEqual([])
		expect(images(container)).toEqual([])
		expect(screen.getByTestId('scene-room')).toHaveStyle({
			backgroundColor: surfaces.tint,
		})

		await advance(IMAGE_RETRY_DELAY_MS)
		expect(images(container).sort()).toEqual([...all].sort())
		fail(container, ...all)
		await advance(IMAGE_RETRY_DELAY_MS)
		expect(images(container)).toEqual([])
		await advance(IMAGE_RETRY_DELAY_MS)
		expect(images(container).sort()).toEqual([...all].sort())

		await load(container, url('day'), url('1715'))
		expect(visibleBackgrounds().map(([src]) => src)).toEqual([
			url('day'),
			url('1715'),
		])
		expect(images(container)).not.toContain(NIGHT_OFF)
	})

	test('keeps following people with the seat lights while a substitute is shown', async () => {
		const { container, rerender } = render(monitor({ time: '18:00' }))
		await load(container, url('1715'), LIGHT_1)
		fail(container, url('1815'))
		rerender(monitor({ time: '18:00', seats: [seat(1)] }))
		expect(litKinds(1)).toEqual(['light'])
		expect(image(container, LIGHT_1)).toHaveAttribute('data-animated', 'true')
	})

	test('opens no image of a room that is neither shown nor next', () => {
		const { container } = render(
			monitor({
				rooms: ['a', 'b', 'c'].map(createRoom),
				time: '12:00',
			}),
		)
		expect(images(container)).toEqual([
			url('day', 'a'),
			url('1715', 'a'),
			url('day', 'b'),
			url('1715', 'b'),
		])
	})
})
