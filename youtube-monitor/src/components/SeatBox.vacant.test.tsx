import { render, screen } from '@testing-library/react'
import type { Seat } from '../types/api'
import type { SeatProps } from './SeatBox'

vi.mock('next-i18next/pages', async () =>
	(await import('../dev/test-translation')).mockTranslationModule(),
)

vi.mock('next/font/google', () => ({
	M_PLUS_Rounded_1c: vi.fn(() => ({
		style: { fontFamily: 'M PLUS Rounded 1c' },
		className: 'mock-font-class',
	})),
	Source_Code_Pro: vi.fn(() => ({
		style: { fontFamily: 'mock-source-code-pro' },
		className: 'mock-source-code-pro-class',
	})),
}))

test.each([
	['general', false, undefined, '!123'],
	['member', true, undefined, '/123'],
	// 空席にも、同じ部屋のほかの席のデータが渡ることがある。
	[
		'general with the data of another seat',
		false,
		{ user_display_name: 'ほかの人', work_name: '作業' } as Seat,
		'!123',
	],
])(
	'renders a vacant %s seat',
	async (_, memberOnly, processingSeat, command) => {
		const { default: SeatBox } = await import('./SeatBox')
		const props: SeatProps = {
			globalSeatId: 123,
			isUsed: false,
			memberOnly,
			hoursRemaining: 0,
			minutesRemaining: 0,
			hoursElapsed: 0,
			minutesElapsed: 0,
			elapsedRatio: 0,
			processingSeat,
			seatPosition: { x: 0, y: 0, rotate: 0 },
			seatShape: { widthPx: 140, heightPx: 100 },
			menuImageMap: new Map<string, string>(),
		}

		render(<SeatBox {...props} />)

		expect(screen.getByText(command)).toBeInTheDocument()
		expect(screen.queryByText('ほかの人')).not.toBeInTheDocument()
		expect(screen.queryByTestId('seat-accent-bar')).not.toBeInTheDocument()
	},
)
