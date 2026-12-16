import { render, screen } from '@testing-library/react'
import { Timestamp } from 'firebase/firestore'
import type { MonitorFirestoreData } from '../hooks/use-monitor-firestore-data'
import Seats from './MainContent'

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

const monitorData = (
	workNameTrend: MonitorFirestoreData['workNameTrend'],
): MonitorFirestoreData => ({
	menuItems: [],
	generalSeats: [],
	memberSeats: [],
	constants: {
		max_seats: 10,
		member_max_seats: 5,
		min_vacancy_rate: 0.2,
		youtube_membership_enabled: false,
		fixed_max_seats_enabled: true,
	},
	workNameTrend,
})

describe('MainContent work-name-trend display', () => {
	beforeEach(() => {
		vi.stubEnv('NEXT_PUBLIC_ROOM_CONFIG', 'DEV')
		vi.stubEnv('NEXT_PUBLIC_API_ENDPOINT', 'http://localhost:3000')
		vi.stubEnv('NEXT_PUBLIC_API_KEY', 'ci-dummy-api-key')
		vi.stubGlobal(
			'fetch',
			vi.fn().mockResolvedValue({ ok: true, json: async () => ({}) }),
		)
		vi.spyOn(console, 'log').mockImplementation(() => undefined)
	})

	afterEach(() => {
		vi.restoreAllMocks()
		vi.unstubAllGlobals()
		vi.unstubAllEnvs()
	})

	test('shows safe waiting text for an empty trend', () => {
		render(
			<Seats
				data={monitorData({ ranking: [], ranked_at: Timestamp.fromMillis(1) })}
				onReadError={vi.fn()}
			/>,
		)

		expect(screen.getByTestId('trend-content').textContent).toBe('集計中です')
	})

	test('renders valid trend data passed to the component', () => {
		render(
			<Seats
				data={monitorData({
					ranking: [{ rank: 1, genre: '語学', count: 9, examples: ['英単語'] }],
					ranked_at: Timestamp.fromMillis(1),
				})}
				onReadError={vi.fn()}
			/>,
		)

		expect(screen.getByTestId('trend-content').textContent).toBe(
			'語学9人英単語',
		)
	})
})
