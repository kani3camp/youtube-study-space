import { act, render, screen } from '@testing-library/react'
import { type QueryDocumentSnapshot, Timestamp } from 'firebase/firestore'
import type { ReactNode } from 'react'
import { numSeatsOfRoomLayouts } from '../lib/common'
import {
	firestoreConstantsConverter,
	firestoreSeatConverter,
} from '../lib/firestore'
import { Monitor } from '../pages/index'
import { getAllRooms } from '../rooms/rooms-config'

const { listeners, bgmMounts } = vi.hoisted(() => ({
	listeners: new Map<string, (snapshot: unknown) => void>(),
	bgmMounts: vi.fn(),
}))

vi.mock('firebase/firestore', async (importOriginal) => ({
	...(await importOriginal<typeof import('firebase/firestore')>()),
	collection: (_db: unknown, path: string) => ({ path }),
	doc: (_db: unknown, collectionName: string, id: string) => ({
		withConverter: () => ({ path: `${collectionName}/${id}` }),
	}),
	getFirestore: () => ({}),
	onSnapshot: (
		{ path }: { path: string },
		_options: unknown,
		next: (snapshot: unknown) => void,
	) => {
		listeners.set(path, next)
		return () => listeners.delete(path)
	},
	orderBy: () => ({}),
	query: (reference: unknown) => ({ withConverter: () => reference }),
}))
vi.mock('../lib/firestore', async (importOriginal) => ({
	...(await importOriginal<typeof import('../lib/firestore')>()),
	getFirebaseApp: () => ({}),
}))
vi.mock('next/router', () => ({ useRouter: () => ({ query: {} }) }))
vi.mock('next/font/google', () => ({
	M_PLUS_Rounded_1c: () => ({ style: { fontFamily: 'mock-font' } }),
	Source_Code_Pro: () => ({ style: { fontFamily: 'mock-code-font' } }),
}))
vi.mock('next-i18next/pages', async () =>
	(await import('../dev/test-translation')).mockTranslationModule(),
)
vi.mock('./MonitorAuthGate', () => ({
	default: ({ children }: { children: ReactNode }) => children,
}))
vi.mock('./BgmPlayer', async () => {
	const { useEffect } = await import('react')
	return {
		default: () => {
			useEffect(() => {
				bgmMounts()
			}, [])
			return <div data-testid="bgm" />
		},
	}
})

const healthy = {
	'schema-version': 2,
	'top-bar-color': '#336699',
	'num-stars': 5,
}
const futureVersion = { ...healthy, 'schema-version': 3 }
const malformed = { ...healthy, 'top-bar-color': 0 }

const seatDocument = (path: SeatPath, seatId: number, appearance: unknown) => ({
	'seat-id': seatId,
	'user-id': `user-${seatId}`,
	'user-display-name': `${path}の${seatId}番`,
	'work-name': `work${seatId}`,
	'entered-at': Timestamp.now(),
	until: Timestamp.fromMillis(Date.now() + 3_600_000),
	appearance,
	'menu-code': '',
	state: 'work',
	'user-profile-image-url': '',
})

/** Firestore に保存された形の文書を、実際の変換処理を通して届ける。 */
const convert =
	<T,>(
		converter: {
			fromFirestore: (snapshot: QueryDocumentSnapshot, options: object) => T
		},
		document: object,
	) =>
	() =>
		converter.fromFirestore(
			{ data: () => document } as unknown as QueryDocumentSnapshot,
			{},
		)

const emitDocs = (path: string, docs: { data: () => unknown }[]) =>
	listeners.get(path)?.({
		metadata: { fromCache: false },
		docs,
		docChanges: () => docs,
	})
const emitSeats = (path: string, documents: object[]) =>
	emitDocs(
		path,
		documents.map((document) => ({
			data: convert(firestoreSeatConverter, document),
		})),
	)

type SeatPath = 'seats' | 'member-seats'

/** numPeople 人のうち、最初の1人の外見だけを差し替える。 */
const seatsWith = (
	path: SeatPath,
	numPeople: number,
	firstAppearance: unknown,
) =>
	Array.from({ length: numPeople }, (_, index) =>
		seatDocument(path, index + 1, index === 0 ? firstAppearance : healthy),
	)

const seatOf = (path: SeatPath, seatId: number) =>
	screen
		.getByText(`${path}の${seatId}番`)
		.closest<HTMLElement>('[data-seat-state]')
const hasAccentBar = (seat: HTMLElement | null) =>
	seat?.querySelector('[data-testid="seat-accent-bar"]') !== null

const seatRequests = () =>
	vi
		.mocked(fetch)
		.mock.calls.filter(([url]) =>
			String(url).endsWith('/set_desired_max_seats'),
		)
		.map(([, init]) => JSON.parse(String(init?.body)))

describe('a seat whose appearance cannot be read', () => {
	beforeEach(() => {
		listeners.clear()
		bgmMounts.mockClear()
		vi.useFakeTimers({ now: new Date('2026-12-12T10:27:20') })
		vi.stubEnv('NEXT_PUBLIC_ROOM_CONFIG', 'DEV')
		vi.stubEnv('NEXT_PUBLIC_API_KEY', 'ci-dummy-api-key')
		vi.stubGlobal(
			'fetch',
			vi.fn().mockResolvedValue({ ok: true, json: async () => ({}) }),
		)
		vi.spyOn(console, 'log').mockImplementation(() => undefined)
		vi.spyOn(console, 'error').mockImplementation(() => undefined)
	})
	afterEach(() => {
		vi.useRealTimers()
		vi.unstubAllGlobals()
		vi.unstubAllEnvs()
	})

	const MIN_VACANCY_RATE = 0.2
	const numSeats = () => {
		const rooms = getAllRooms()
		return {
			basic: {
				seats: numSeatsOfRoomLayouts(rooms.generalBasicRooms),
				'member-seats': numSeatsOfRoomLayouts(rooms.memberBasicRooms),
			},
			firstTemporaryRoom: {
				seats: rooms.generalTemporaryRooms[0].seats.length,
				'member-seats': rooms.memberTemporaryRooms[0].seats.length,
			},
		}
	}

	/** 現在の席数を実際と変えておき、希望席数が必ず送られるようにする。 */
	const emitConstants = (isFixed: boolean) =>
		listeners.get('config/constants')?.({
			metadata: { fromCache: false },
			exists: () => true,
			data: convert(firestoreConstantsConverter, {
				'max-seats': 1,
				'member-max-seats': 1,
				'min-vacancy-rate': MIN_VACANCY_RATE,
				'youtube-membership-enabled': true,
				'fixed-max-seats-enabled': isFixed,
			}),
		})

	const start = async (
		people: Record<SeatPath, object[]>,
		isFixed: boolean,
	) => {
		const view = render(<Monitor />)
		await act(async () => {
			emitDocs('menu', [])
			emitDocs('work-name-trend', [])
			emitSeats('seats', people.seats)
			emitSeats('member-seats', people['member-seats'])
			emitConstants(isFixed)
		})
		return view
	}

	test.each([
		['general', 'variable', 'seats', false],
		['general', 'fixed', 'seats', true],
		['member', 'variable', 'member-seats', false],
		['member', 'fixed', 'member-seats', true],
	] as const)(
		'still counts as a person when deciding the %s seats in %s mode',
		async (_seatType, _mode, path, isFixed) => {
			const { basic, firstTemporaryRoom } = numSeats()
			// 1人でも数え落とすと、臨時の部屋を足さなくなる人数にする。
			const numPeople = Math.floor(basic[path] * (1 - MIN_VACANCY_RATE)) + 1
			await start(
				{
					seats: [],
					'member-seats': [],
					[path]: seatsWith(path, numPeople, futureVersion),
				},
				isFixed,
			)

			const desired = {
				...basic,
				[path]: basic[path] + (isFixed ? 0 : firstTemporaryRoom[path]),
			}
			expect(seatRequests()).toEqual([
				{
					desired_max_seats: desired.seats,
					desired_member_max_seats: desired['member-seats'],
				},
			])
			expect(document.body).toHaveTextContent(`${numPeople}人が着席中`)
			expect(seatOf(path, 1)).toHaveTextContent('work1')
			expect(hasAccentBar(seatOf(path, 1))).toBe(false)
		},
	)

	test.each([
		['general', 'an unknown version', 'seats', futureVersion],
		['member', 'malformed fields', 'member-seats', malformed],
	] as const)(
		'leaves the rest of the screen running, and a %s seat with %s returns with the next valid update',
		async (_seatType, _problem, path, appearance) => {
			const people = {
				seats: seatsWith('seats', 3, healthy),
				'member-seats': seatsWith('member-seats', 3, healthy),
			}
			await start(people, true)
			const bgm = screen.getByTestId('bgm')

			await act(async () => emitSeats(path, seatsWith(path, 3, appearance)))
			expect(hasAccentBar(seatOf(path, 1))).toBe(false)
			expect(seatOf(path, 1)).not.toHaveTextContent('★')
			for (const [otherPath, seatId] of [
				[path, 2],
				[path, 3],
				[path === 'seats' ? 'member-seats' : 'seats', 1],
			] as const) {
				expect(hasAccentBar(seatOf(otherPath, seatId))).toBe(true)
				expect(seatOf(otherPath, seatId)).toHaveTextContent('★×5')
			}
			expect(console.error).toHaveBeenCalledExactlyOnceWith(
				expect.stringContaining(`${path}/1 without its appearance`),
			)

			expect(screen.getByText('10:27')).toBeInTheDocument()
			await act(async () => {
				await vi.advanceTimersByTimeAsync(60_000)
			})
			expect(screen.getByText('10:28')).toBeInTheDocument()
			expect(screen.getByTestId('bgm')).toBe(bgm)
			expect(bgmMounts).toHaveBeenCalledOnce()

			await act(async () => emitSeats(path, people[path]))
			expect(hasAccentBar(seatOf(path, 1))).toBe(true)
			expect(seatOf(path, 1)).toHaveTextContent('★×5')
			expect(bgmMounts).toHaveBeenCalledOnce()
		},
	)
})
