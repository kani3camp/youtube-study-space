import { act, render, screen } from '@testing-library/react'
import {
	type QueryDocumentSnapshot,
	type SnapshotOptions,
	Timestamp,
} from 'firebase/firestore'
import { firestoreWorkNameTrendConverter } from '../lib/firestore'
import Seats from './MainContent'

const firestoreMocks = vi.hoisted(() => ({
	subscriptions: new Map<
		string,
		{
			next: (snapshot: unknown) => void
			fail: (error?: unknown) => void
			unsubscribe: ReturnType<typeof vi.fn>
		}
	>(),
}))

vi.mock('firebase/firestore', async (importOriginal) => ({
	...(await importOriginal<typeof import('firebase/firestore')>()),
	collection: vi.fn((_db, path: string) => ({ path })),
	doc: vi.fn((_db, collectionName: string, id: string) => ({
		withConverter: () => ({ path: `${collectionName}/${id}` }),
	})),
	getFirestore: vi.fn(() => ({})),
	onSnapshot: vi.fn(
		(
			{ path }: { path: string },
			next: (snapshot: unknown) => void,
			fail: (error?: unknown) => void,
		) => {
			const unsubscribe = vi.fn()
			firestoreMocks.subscriptions.set(path, { next, fail, unsubscribe })
			return unsubscribe
		},
	),
	query: vi.fn((reference) => ({ withConverter: () => reference })),
}))

vi.mock('next/router', () => ({
	useRouter: () => ({ query: {} }),
}))
vi.mock('next-i18next/pages', async () =>
	(await import('../dev/test-translation')).mockTranslationModule(),
)
vi.mock('next/font/google', () => ({
	M_PLUS_Rounded_1c: () => ({ style: { fontFamily: 'mock-font' } }),
	Source_Code_Pro: () => ({ style: { fontFamily: 'mock-code-font' } }),
}))
vi.mock('../lib/firebase-config', () => ({
	getFirebaseConfig: () => ({
		projectId: 'ci-dummy-project',
		apiKey: 'ci-dummy-key',
	}),
}))
vi.mock('../lib/firestore', async (importOriginal) => ({
	...(await importOriginal<typeof import('../lib/firestore')>()),
	getFirebaseApp: vi.fn(() => ({})),
}))

const trendSnapshotFromRawDoc = (raw: Record<string, unknown>) => ({
	docs: [
		{
			data: () =>
				firestoreWorkNameTrendConverter.fromFirestore(
					{ data: () => raw } as unknown as QueryDocumentSnapshot,
					{} as SnapshotOptions,
				),
		},
	],
})

const emitConstants = async () => {
	await act(async () => {
		firestoreMocks.subscriptions.get('config/constants')?.next({
			exists: () => true,
			data: () => ({
				max_seats: 10,
				member_max_seats: 5,
				min_vacancy_rate: 0.2,
				youtube_membership_enabled: false,
				fixed_max_seats_enabled: true,
			}),
		})
	})
}

describe('MainContent work-name-trend resilience', () => {
	beforeEach(() => {
		firestoreMocks.subscriptions.clear()
		vi.stubEnv('NEXT_PUBLIC_ROOM_CONFIG', 'DEV')
		vi.stubEnv('NEXT_PUBLIC_API_ENDPOINT', 'http://localhost:3000')
		vi.stubEnv('NEXT_PUBLIC_API_KEY', 'ci-dummy-api-key')
		vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true }))
		vi.spyOn(console, 'log').mockImplementation(() => undefined)
		vi.spyOn(console, 'warn').mockImplementation(() => undefined)
	})

	afterEach(() => {
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
		vi.unstubAllEnvs()
	})

	test('falls back to safe waiting text when only malformed trend snapshots arrive', async () => {
		const onReadError = vi.fn()
		render(<Seats menuItems={[]} onReadError={onReadError} />)
		await emitConstants()

		const rawMalicious = 'in json.Unmarshal(): RAW_AI_RESPONSE_SECRET'
		act(() => {
			firestoreMocks.subscriptions.get('work-name-trend')?.next(
				trendSnapshotFromRawDoc({
					ranking: rawMalicious,
					'ranked-at': Timestamp.fromMillis(1_000),
				}),
			)
		})

		expect(screen.getByTestId('trend-content').textContent).toBe('集計中です')
		expect(document.body.textContent).not.toContain(rawMalicious)
		expect(document.body.textContent).not.toContain('InvalidWorkNameTrendError')
		expect(onReadError).not.toHaveBeenCalled()
	})

	test('keeps the previous valid trend displayed when a subsequent malformed snapshot arrives', async () => {
		const onReadError = vi.fn()
		render(<Seats menuItems={[]} onReadError={onReadError} />)
		await emitConstants()

		act(() => {
			firestoreMocks.subscriptions.get('work-name-trend')?.next(
				trendSnapshotFromRawDoc({
					ranking: [
						{
							rank: 1,
							genre: '語学',
							count: 9,
							examples: ['英単語'],
						},
					],
					'ranked-at': Timestamp.fromMillis(1_000),
				}),
			)
		})
		expect(screen.getByTestId('trend-content').textContent).toBe(
			'語学9人英単語',
		)

		for (const malformed of [
			{ ranking: null, 'ranked-at': Timestamp.fromMillis(2_000) },
			{
				ranking: [{ rank: 1, genre: '不正ジャンル', count: 1, examples: null }],
				'ranked-at': Timestamp.fromMillis(3_000),
			},
			{
				ranking: [
					{ rank: 1, genre: '欠落ジャンル', count: 1, examples: ['例'] },
				],
			},
		]) {
			act(() => {
				firestoreMocks.subscriptions
					.get('work-name-trend')
					?.next(trendSnapshotFromRawDoc(malformed))
			})
			expect(screen.getByTestId('trend-content').textContent).toBe(
				'語学9人英単語',
			)
		}

		expect(onReadError).not.toHaveBeenCalled()
	})
})
